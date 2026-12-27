// svc-java is the Java implementation of the demo mesh service contract
// (examples/mesh/CONTRACT.md, design §32): JDK HttpServer on virtual threads,
// java.net.http.HttpClient for downstream calls, Prometheus client_java 1.x.
package demo;

import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;
import io.prometheus.metrics.core.metrics.Counter;
import io.prometheus.metrics.core.metrics.Histogram;
import io.prometheus.metrics.core.metrics.Info;
import io.prometheus.metrics.exporter.httpserver.MetricsHandler;

import java.io.IOException;
import java.io.InputStream;
import java.net.ConnectException;
import java.net.InetSocketAddress;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.net.http.HttpTimeoutException;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.ThreadLocalRandom;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

public final class Main {

    record Downstream(String name, URI url, boolean critical) {}

    // ---- configuration ---------------------------------------------------

    static final String NAME = env("SERVICE_NAME", "svc");
    static final boolean GATEWAY = env("MODE", "service").equals("gateway");
    static final int PORT = envInt("PORT", 8080);
    static final double PROB = envDouble("CALL_PROBABILITY", 0.7);
    static final int MAX_HOPS = envInt("MAX_HOPS", 5);
    static final int WORK_MIN = envInt("WORK_MIN_MS", 5);
    static final int WORK_MAX = envInt("WORK_MAX_MS", 30);
    static final Duration TIMEOUT = parseDuration(System.getenv("UPSTREAM_TIMEOUT"), Duration.ofMillis(800));
    static final List<Downstream> CHILDREN = parseDownstreams(System.getenv("DOWNSTREAMS"));

    // ---- metrics (same names/labels as every other stack) -----------------

    static final Counter REQUESTS = Counter.builder()
            .name("demo_http_requests_total").help("Requests served.")
            .labelNames("service", "code").register();
    static final Histogram DURATION = Histogram.builder()
            .name("demo_http_request_duration_seconds").help("Request latency.")
            .labelNames("service").classicOnly()
            .classicUpperBounds(.005, .01, .025, .05, .1, .25, .5, .75, 1, 1.5, 2, 3, 5)
            .register();
    static final Counter CALLS = Counter.builder()
            .name("demo_downstream_calls_total").help("Calls to downstreams by outcome.")
            .labelNames("service", "downstream", "outcome").register();
    static final Info INFO = Info.builder()
            .name("demo_service_info").help("Which stack implements this service (always 1).")
            .labelNames("service", "stack", "runtime").register();

    // A new connection per call (Connection: close) so Toxiproxy re-resolves DNS
    // and spreads calls over replicas. "connection" is a restricted header in the
    // JDK client; the Dockerfile allows it with -Djdk.httpclient.allowRestrictedHeaders.
    static final HttpClient CLIENT = HttpClient.newBuilder()
            .version(HttpClient.Version.HTTP_1_1)
            .connectTimeout(Duration.ofSeconds(2))
            .build();

    static final ExecutorService VIRTUAL = Executors.newVirtualThreadPerTaskExecutor();

    public static void main(String[] args) throws IOException {
        INFO.setLabelValues(NAME, "java", "java " + Runtime.version());

        HttpServer server = HttpServer.create(new InetSocketAddress(PORT), 1024);
        server.setExecutor(VIRTUAL);
        server.createContext("/work", Main::work);
        server.createContext("/healthz", ex -> reply(ex, 200, "ok", null));
        server.createContext("/metrics", new MetricsHandler());
        server.start();

        // The JVM already exits on SIGTERM; the hook just closes the listener first.
        Runtime.getRuntime().addShutdownHook(new Thread(() -> server.stop(0)));
        System.out.printf("%s (java %s) listening on :%d, downstreams=%d gateway=%b%n",
                NAME, Runtime.version(), PORT, CHILDREN.size(), GATEWAY);
    }

    // ---- request handling -------------------------------------------------

    static void work(HttpExchange ex) throws IOException {
        long start = System.nanoTime();
        int code = 200;
        try (ex) {
            int hops = parseIntOr(ex.getRequestHeaders().getFirst("X-Hops"), 0);
            ThreadLocalRandom rnd = ThreadLocalRandom.current();
            Thread.sleep(WORK_MIN + rnd.nextInt(Math.max(1, WORK_MAX - WORK_MIN + 1)));

            List<Downstream> chosen = choose(hops, rnd);

            // Call them in parallel, one virtual thread each.
            List<Future<String>> futures = new ArrayList<>();
            for (Downstream d : chosen) {
                futures.add(VIRTUAL.submit(() -> call(d, hops + 1)));
            }
            String failedCritical = null;
            boolean degraded = false;
            for (int i = 0; i < chosen.size(); i++) {
                Downstream d = chosen.get(i);
                String outcome = futures.get(i).get();
                if (outcome.equals("ok")) {
                    CALLS.labelValues(NAME, d.name(), "ok").inc();
                } else if (d.critical()) {
                    CALLS.labelValues(NAME, d.name(), outcome).inc();
                    failedCritical = d.name();
                } else {
                    CALLS.labelValues(NAME, d.name(), "fallback").inc();
                    degraded = true;
                }
            }

            if (failedCritical != null) {
                code = 503;
                reply(ex, code, NAME + ": critical dependency " + failedCritical + " failed\n", null);
                return;
            }
            reply(ex, code, "%s ok (hops=%d, called=%d, degraded=%b, stack=java)\n"
                    .formatted(NAME, hops, chosen.size(), degraded), degraded ? "true" : null);
        } catch (Exception e) {
            code = 500;
            try { reply(ex, code, e.toString(), null); } catch (IOException ignored) { }
        } finally {
            REQUESTS.labelValues(NAME, String.valueOf(code)).inc();
            DURATION.labelValues(NAME).observe((System.nanoTime() - start) / 1e9);
        }
    }

    static List<Downstream> choose(int hops, ThreadLocalRandom rnd) {
        if (hops >= MAX_HOPS || CHILDREN.isEmpty()) return List.of();
        if (GATEWAY) {
            List<Downstream> shuffled = new ArrayList<>(CHILDREN);
            Collections.shuffle(shuffled, rnd);
            int k = 1 + rnd.nextInt(Math.min(3, CHILDREN.size()));
            return shuffled.subList(0, k);
        }
        List<Downstream> out = new ArrayList<>();
        for (Downstream d : CHILDREN) {
            if (rnd.nextDouble() < PROB) out.add(d);
        }
        return out;
    }

    /** Returns ok | error | timeout. */
    static String call(Downstream d, int hops) {
        HttpRequest req = HttpRequest.newBuilder(d.url())
                .timeout(TIMEOUT)
                .header("X-Hops", String.valueOf(hops))
                .header("Connection", "close")
                .GET().build();
        try {
            HttpResponse<Void> resp = CLIENT.send(req, HttpResponse.BodyHandlers.discarding());
            return resp.statusCode() >= 500 ? "error" : "ok";
        } catch (HttpTimeoutException e) {
            return "timeout";
        } catch (ConnectException e) {
            return "error";
        } catch (IOException e) {
            return "error";
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            return "error";
        }
    }

    static void reply(HttpExchange ex, int code, String body, String degraded) throws IOException {
        byte[] b = body.getBytes(StandardCharsets.UTF_8);
        ex.getResponseHeaders().set("Content-Type", "text/plain; charset=utf-8");
        if (degraded != null) ex.getResponseHeaders().set("X-Degraded", degraded);
        try (InputStream in = ex.getRequestBody()) { in.readAllBytes(); }
        ex.sendResponseHeaders(code, b.length);
        ex.getResponseBody().write(b);
        ex.getResponseBody().close();
    }

    // ---- helpers ----------------------------------------------------------

    static List<Downstream> parseDownstreams(String s) {
        List<Downstream> out = new ArrayList<>();
        if (s == null) return out;
        for (String raw : s.split(",")) {
            String part = raw.trim();
            if (part.isEmpty()) continue;
            boolean critical = part.endsWith("!");
            part = part.replaceAll("[!?]+$", "");
            int at = part.indexOf('@');
            if (at < 0) throw new IllegalArgumentException("bad DOWNSTREAMS entry \"" + raw + "\" (want name@host:port! or ?)");
            out.add(new Downstream(part.substring(0, at), URI.create("http://" + part.substring(at + 1) + "/work"), critical));
        }
        return List.copyOf(out);
    }

    /** Go-style durations as used in compose: "800ms", "1.2s", "2s". */
    static Duration parseDuration(String s, Duration def) {
        if (s == null) return def;
        Matcher m = Pattern.compile("^(\\d+(?:\\.\\d+)?)(ms|s|m)$").matcher(s.trim());
        if (!m.matches()) return def;
        double n = Double.parseDouble(m.group(1));
        long ms = switch (m.group(2)) {
            case "ms" -> (long) n;
            case "s" -> (long) (n * 1000);
            default -> (long) (n * 60_000);
        };
        return Duration.ofMillis(ms);
    }

    static String env(String k, String def) {
        String v = System.getenv(k);
        return v == null || v.isEmpty() ? def : v;
    }

    static int envInt(String k, int def) { return parseIntOr(System.getenv(k), def); }

    static int parseIntOr(String v, int def) {
        try { return v == null ? def : Integer.parseInt(v.trim()); } catch (NumberFormatException e) { return def; }
    }

    static double envDouble(String k, double def) {
        try { String v = System.getenv(k); return v == null ? def : Double.parseDouble(v); } catch (NumberFormatException e) { return def; }
    }
}

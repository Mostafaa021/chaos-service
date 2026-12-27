// svc-dotnet is the .NET implementation of the demo mesh service contract
// (examples/mesh/CONTRACT.md, design §32): ASP.NET Core minimal API on Kestrel,
// HttpClient for downstream calls, prometheus-net for metrics.
using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Text.RegularExpressions;
using Prometheus;

var cfg = Config.FromEnvironment();

// ---- metrics (same names/labels as every other stack) ---------------------

Metrics.SuppressDefaultMetrics(); // keep /metrics to the contract's series
var requests = Metrics.CreateCounter("demo_http_requests_total", "Requests served.",
    new CounterConfiguration { LabelNames = ["service", "code"] });
var duration = Metrics.CreateHistogram("demo_http_request_duration_seconds", "Request latency.",
    new HistogramConfiguration
    {
        LabelNames = ["service"],
        Buckets = [.005, .01, .025, .05, .1, .25, .5, .75, 1, 1.5, 2, 3, 5],
    });
var calls = Metrics.CreateCounter("demo_downstream_calls_total", "Calls to downstreams by outcome.",
    new CounterConfiguration { LabelNames = ["service", "downstream", "outcome"] });
Metrics.CreateGauge("demo_service_info", "Which stack implements this service (always 1).",
        new GaugeConfiguration { LabelNames = ["service", "stack", "runtime"] })
    .WithLabels(cfg.Name, "dotnet", RuntimeInformation.FrameworkDescription).Set(1);

// One shared HttpClient (the .NET guidance) with no connection reuse: every
// request also carries "Connection: close" so Toxiproxy spreads calls over replicas.
var http = new HttpClient(new SocketsHttpHandler
{
    ConnectTimeout = TimeSpan.FromSeconds(2),
    PooledConnectionLifetime = TimeSpan.Zero,
})
{ Timeout = Timeout.InfiniteTimeSpan }; // per-call timeout comes from a CancellationToken

// ---- web host --------------------------------------------------------------

var builder = WebApplication.CreateSlimBuilder(args);
builder.WebHost.UseUrls($"http://0.0.0.0:{cfg.Port}");
builder.Logging.SetMinimumLevel(LogLevel.Warning);
builder.Services.Configure<HostOptions>(o => o.ShutdownTimeout = TimeSpan.FromSeconds(1));
var app = builder.Build();

app.MapGet("/healthz", () => Results.Text("ok"));
app.MapGet("/metrics", async ctx =>
{
    ctx.Response.ContentType = "text/plain; version=0.0.4; charset=utf-8";
    await Metrics.DefaultRegistry.CollectAndExportAsTextAsync(ctx.Response.Body, ctx.RequestAborted);
});
app.MapGet("/work", (RequestDelegate)WorkAsync);

Console.WriteLine($"{cfg.Name} ({RuntimeInformation.FrameworkDescription}) listening on :{cfg.Port}, " +
                  $"downstreams={cfg.Children.Count} gateway={cfg.Gateway}");
app.Run(); // the generic host stops gracefully on SIGTERM

// ---- request helpers ---------------------------------------------------------

// GET /work: own work, random downstream calls in parallel, 503 on a failed critical call.
async Task WorkAsync(HttpContext ctx)
{
    var sw = Stopwatch.StartNew();
    var code = 200;
    try
    {
        int.TryParse(ctx.Request.Headers["X-Hops"], out var hops);
        await Task.Delay(cfg.WorkMin + Random.Shared.Next(Math.Max(1, cfg.WorkMax - cfg.WorkMin + 1)));

        var chosen = Choose(hops);
        var outcomes = await Task.WhenAll(chosen.Select(d => Call(d, hops + 1)));

        string? failedCritical = null;
        var degraded = false;
        for (var i = 0; i < chosen.Count; i++)
        {
            var d = chosen[i];
            if (outcomes[i] == "ok")
                calls.WithLabels(cfg.Name, d.Name, "ok").Inc();
            else if (d.Critical)
            {
                calls.WithLabels(cfg.Name, d.Name, outcomes[i]).Inc();
                failedCritical = d.Name;
            }
            else
            {
                calls.WithLabels(cfg.Name, d.Name, "fallback").Inc();
                degraded = true;
            }
        }

        if (failedCritical is not null)
        {
            code = 503;
            ctx.Response.StatusCode = code;
            await ctx.Response.WriteAsync($"{cfg.Name}: critical dependency {failedCritical} failed\n");
            return;
        }
        if (degraded) ctx.Response.Headers["X-Degraded"] = "true";
        await ctx.Response.WriteAsync(
            $"{cfg.Name} ok (hops={hops}, called={chosen.Count}, degraded={degraded.ToString().ToLowerInvariant()}, stack=dotnet)\n");
    }
    finally
    {
        requests.WithLabels(cfg.Name, code.ToString()).Inc();
        duration.WithLabels(cfg.Name).Observe(sw.Elapsed.TotalSeconds);
    }
}

List<Downstream> Choose(int hops)
{
    if (hops >= cfg.MaxHops || cfg.Children.Count == 0) return [];
    if (cfg.Gateway)
    {
        var k = 1 + Random.Shared.Next(Math.Min(3, cfg.Children.Count));
        return cfg.Children.OrderBy(_ => Random.Shared.Next()).Take(k).ToList();
    }
    return cfg.Children.Where(_ => Random.Shared.NextDouble() < cfg.Prob).ToList();
}

// Call returns ok | error | timeout.
async Task<string> Call(Downstream d, int hops)
{
    using var cts = new CancellationTokenSource(cfg.Timeout);
    using var req = new HttpRequestMessage(HttpMethod.Get, d.Url);
    req.Headers.Add("X-Hops", hops.ToString());
    req.Headers.ConnectionClose = true;
    try
    {
        using var resp = await http.SendAsync(req, HttpCompletionOption.ResponseContentRead, cts.Token);
        return (int)resp.StatusCode >= 500 ? "error" : "ok";
    }
    catch (OperationCanceledException) when (cts.IsCancellationRequested)
    {
        return "timeout";
    }
    catch (Exception)
    {
        return "error";
    }
}

record Downstream(string Name, Uri Url, bool Critical);

sealed record Config(
    string Name, bool Gateway, int Port, double Prob, int MaxHops,
    int WorkMin, int WorkMax, TimeSpan Timeout, List<Downstream> Children)
{
    public static Config FromEnvironment() => new(
        Name: Env("SERVICE_NAME", "svc"),
        Gateway: Env("MODE", "service") == "gateway",
        Port: EnvInt("PORT", 8080),
        Prob: double.TryParse(Environment.GetEnvironmentVariable("CALL_PROBABILITY"),
            System.Globalization.CultureInfo.InvariantCulture, out var p) ? p : 0.7,
        MaxHops: EnvInt("MAX_HOPS", 5),
        WorkMin: EnvInt("WORK_MIN_MS", 5),
        WorkMax: EnvInt("WORK_MAX_MS", 30),
        Timeout: ParseDuration(Environment.GetEnvironmentVariable("UPSTREAM_TIMEOUT"), TimeSpan.FromMilliseconds(800)),
        Children: ParseDownstreams(Environment.GetEnvironmentVariable("DOWNSTREAMS")));

    static string Env(string k, string def) =>
        Environment.GetEnvironmentVariable(k) is { Length: > 0 } v ? v : def;

    static int EnvInt(string k, int def) =>
        int.TryParse(Environment.GetEnvironmentVariable(k), out var v) ? v : def;

    // Go-style durations as used in compose: "800ms", "1.2s", "2s".
    static TimeSpan ParseDuration(string? s, TimeSpan def)
    {
        var m = Regex.Match(s ?? "", @"^(\d+(?:\.\d+)?)(ms|s|m)$");
        if (!m.Success) return def;
        var n = double.Parse(m.Groups[1].Value, System.Globalization.CultureInfo.InvariantCulture);
        return m.Groups[2].Value switch
        {
            "ms" => TimeSpan.FromMilliseconds(n),
            "s" => TimeSpan.FromSeconds(n),
            _ => TimeSpan.FromMinutes(n),
        };
    }

    static List<Downstream> ParseDownstreams(string? s)
    {
        var list = new List<Downstream>();
        foreach (var raw in (s ?? "").Split(',', StringSplitOptions.RemoveEmptyEntries | StringSplitOptions.TrimEntries))
        {
            var critical = raw.EndsWith('!');
            var part = raw.TrimEnd('!', '?');
            var at = part.IndexOf('@');
            if (at < 0) throw new ArgumentException($"bad DOWNSTREAMS entry \"{raw}\" (want name@host:port! or ?)");
            list.Add(new Downstream(part[..at], new Uri($"http://{part[(at + 1)..]}/work"), critical));
        }
        return list;
    }
}

FROM maven:3.9-eclipse-temurin-25-alpine AS build
WORKDIR /src
COPY pom.xml .
# Resolve dependencies in their own layer so code edits don't re-download them.
RUN mvn -q -B dependency:resolve dependency:resolve-plugins
COPY src ./src
RUN mvn -q -B package -DskipTests

FROM eclipse-temurin:25-jre-alpine
WORKDIR /app
COPY --from=build /src/target/svc-java.jar /app/svc.jar
COPY --from=build /src/target/lib /app/lib
USER 10001
EXPOSE 8080
HEALTHCHECK --interval=2s --timeout=2s --start-period=5s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:8080/healthz || exit 1
# Small fixed heap and serial GC: many small JVMs on one laptop.
ENTRYPOINT ["java", "-XX:+UseSerialGC", "-Xmx96m", "-Xss512k", \
  "-Djdk.httpclient.allowRestrictedHeaders=connection", \
  "-cp", "/app/svc.jar:/app/lib/*", "demo.Main"]

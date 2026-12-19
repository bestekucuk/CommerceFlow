# syntax=docker/dockerfile:1.7
# Build context: this folder plus the named context `contracts` (Avro code generation):
#   docker build --build-context contracts=contracts services/customer-service
FROM eclipse-temurin:17-jdk AS build
WORKDIR /src
COPY --from=contracts . /contracts
COPY gradlew settings.gradle.kts build.gradle.kts ./
COPY gradle ./gradle
RUN chmod +x gradlew && ./gradlew --no-daemon --quiet dependencies -PcontractsDir=/contracts > /dev/null
COPY src ./src
RUN ./gradlew --no-daemon bootJar -x test -PcontractsDir=/contracts

FROM eclipse-temurin:17-jre
# Ubuntu security updates newer than the base image; pebble (an unused service manager that
# belongs to no package, so apt cannot patch it) is removed. Rebuild with --pull --no-cache to refresh.
RUN apt-get update && apt-get upgrade -y && rm -rf /var/lib/apt/lists/* /usr/bin/pebble
# OpenTelemetry Java agent: traces for HTTP, JDBC and logs (trace_id/span_id in the MDC).
# Disabled with OTEL_JAVAAGENT_ENABLED=false.
# (ADD --chmod would also apply 644 to the new /otel directory, making it untraversable
# for the non-root user, so permissions are set explicitly.)
ADD --checksum=sha256:da44154cea128257779c8a782b9651fd7c0c6aa177cd3810f9a867ac8509555d https://github.com/open-telemetry/opentelemetry-java-instrumentation/releases/download/v2.34.0/opentelemetry-javaagent.jar /otel/opentelemetry-javaagent.jar
RUN chmod 755 /otel && chmod 644 /otel/opentelemetry-javaagent.jar && useradd --system --uid 10001 app
WORKDIR /app
COPY --from=build /src/build/libs/app.jar /app/app.jar
USER 10001
EXPOSE 8085
ENTRYPOINT ["java", "-javaagent:/otel/opentelemetry-javaagent.jar", "-XX:MaxRAMPercentage=75", "-jar", "/app/app.jar"]

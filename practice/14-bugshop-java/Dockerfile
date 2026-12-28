# One build for the three services; compose picks the runtime target.
FROM maven:3.9-eclipse-temurin-21 AS build
WORKDIR /src
COPY pom.xml .
COPY storefront/pom.xml storefront/
COPY orders/pom.xml orders/
COPY fulfilment/pom.xml fulfilment/
RUN --mount=type=cache,target=/root/.m2 mvn -q -B dependency:go-offline
COPY . .
RUN --mount=type=cache,target=/root/.m2 mvn -q -B -DskipTests package

FROM eclipse-temurin:21-jre-alpine AS base
ADD --checksum=sha256:da44154cea128257779c8a782b9651fd7c0c6aa177cd3810f9a867ac8509555d \
    https://github.com/open-telemetry/opentelemetry-java-instrumentation/releases/download/v2.34.0/opentelemetry-javaagent.jar \
    /otel/agent.jar
RUN chmod 444 /otel/agent.jar && adduser -D -H app
# Statements as written: literals kept, bound values sent as
# db.query.parameter.N, so Phoenix shows the SQL a request really ran.
# Practice only: on a real system this puts personal data in the traces.
ENV OTEL_INSTRUMENTATION_COMMON_DB_STATEMENT_SANITIZER_ENABLED=false \
    OTEL_INSTRUMENTATION_JDBC_EXPERIMENTAL_CAPTURE_QUERY_PARAMETERS=true
USER app
WORKDIR /app
ENTRYPOINT ["sh", "-c", "exec java -javaagent:/otel/agent.jar $JAVA_OPTS -jar /app/app.jar"]

FROM base AS storefront
COPY --from=build /src/storefront/target/app.jar /app/app.jar

FROM base AS orders
COPY --from=build /src/orders/target/app.jar /app/app.jar

FROM base AS fulfilment
COPY --from=build /src/fulfilment/target/app.jar /app/app.jar

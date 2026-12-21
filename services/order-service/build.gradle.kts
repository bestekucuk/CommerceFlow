import org.jetbrains.kotlin.gradle.dsl.JvmTarget

plugins {
    id("org.springframework.boot") version "4.0.11"
    id("io.spring.dependency-management") version "1.1.7"
    kotlin("jvm") version "2.2.21"
    kotlin("plugin.spring") version "2.2.21"
    id("com.github.davidmc24.gradle.plugin.avro") version "1.9.1"
}

group = "com.commerceflow"
version = "0.0.1-SNAPSHOT"

// Bytecode 17 so the build runs on any JDK 17+ (local machines, CI, Docker).
java {
    sourceCompatibility = JavaVersion.VERSION_17
    targetCompatibility = JavaVersion.VERSION_17
}

kotlin {
    compilerOptions {
        jvmTarget.set(JvmTarget.JVM_17)
        freeCompilerArgs.addAll("-Xjsr305=strict")
    }
}

repositories {
    mavenCentral()
    maven("https://packages.confluent.io/maven/")
}

// Event contracts are generated from contracts/events (CF-003). Override with
// -PcontractsDir=/contracts inside Docker builds. Generated code stays in build/.
val contractsDir = providers.gradleProperty("contractsDir").orElse("../../contracts").get()

avro {
    stringType.set("String")
}

tasks.named<com.github.davidmc24.gradle.plugin.avro.GenerateAvroJavaTask>("generateAvroJava") {
    // the saga: order events produced, commands sent, replies and shipment events consumed; common types first
    setSource(files(
        "$contractsDir/events/common", "$contractsDir/events/order",
        "$contractsDir/events/inventory", "$contractsDir/events/payment",
        "$contractsDir/events/shipment",
    ))
}

// Kotlin must see the generated Java classes (javac still compiles them).
kotlin.sourceSets.named("main") {
    kotlin.srcDir(tasks.named("generateAvroJava"))
}

// Patched versions newer than the ones Spring Boot 4.0.11 manages; drop them once Boot catches up.
extra["httpclient5.version"] = "5.6.6"
extra["httpcore5.version"] = "5.4.4"
extra["opentelemetry.version"] = "1.69.1"

dependencies {
    implementation("org.apache.avro:avro:1.12.2")
    implementation("io.confluent:kafka-avro-serializer:8.1.7")
    implementation("org.springframework.boot:spring-boot-starter-kafka")
    implementation("io.opentelemetry:opentelemetry-api")
    implementation("net.logstash.logback:logstash-logback-encoder:9.0")
    implementation("org.springframework.boot:spring-boot-starter-webmvc")
    implementation("org.springframework.boot:spring-boot-starter-actuator")
    implementation("org.springframework.boot:spring-boot-starter-jdbc")
    implementation("org.springframework.boot:spring-boot-starter-security-oauth2-resource-server")
    implementation("org.springframework.boot:spring-boot-starter-flyway")
    implementation("org.flywaydb:flyway-database-postgresql")
    implementation("tools.jackson.module:jackson-module-kotlin")
    implementation("org.jetbrains.kotlin:kotlin-reflect")
    implementation("io.micrometer:micrometer-registry-prometheus")
    runtimeOnly("org.postgresql:postgresql")

    // patched versions of libraries that kafka-clients and the Avro serializer bring along
    constraints {
        implementation("com.google.guava:guava:33.8.0-jre")
        implementation("org.xerial.snappy:snappy-java:1.1.10.12")
        implementation("at.yawk.lz4:lz4-java:1.16.0")
    }

    testImplementation("org.springframework.boot:spring-boot-starter-webmvc-test")
    testImplementation("org.springframework.boot:spring-boot-starter-security-oauth2-resource-server-test")
    testImplementation("org.springframework.boot:spring-boot-resttestclient")
    testImplementation("org.springframework.boot:spring-boot-restclient")
    testImplementation("org.springframework.boot:spring-boot-testcontainers")
    testImplementation("org.testcontainers:testcontainers-junit-jupiter")
    testImplementation("org.testcontainers:testcontainers-postgresql")
    testImplementation("org.testcontainers:testcontainers-kafka")
    testImplementation("com.tngtech.archunit:archunit-junit5:1.5.1")
    testRuntimeOnly("org.junit.platform:junit-platform-launcher")
}

// Unit tests only: `./gradlew build` must pass without Docker.
tasks.test {
    useJUnitPlatform { excludeTags("integration") }
}

// Testcontainers tests: `./gradlew integrationTest` (requires Docker).
val integrationTest by tasks.registering(Test::class) {
    description = "Runs Testcontainers integration tests (requires Docker)."
    group = "verification"
    useJUnitPlatform { includeTags("integration") }
    testClassesDirs = sourceSets.test.get().output.classesDirs
    classpath = sourceSets.test.get().runtimeClasspath
    shouldRunAfter(tasks.test)
}

tasks.bootJar {
    archiveFileName.set("app.jar")
}

tasks.jar {
    enabled = false
}

package com.commerceflow.payments.support

import com.commerceflow.events.payment.PaymentAuthorized
import com.commerceflow.events.payment.PaymentFailed
import com.commerceflow.events.payment.PaymentRefunded
import com.commerceflow.events.payment.PaymentVoided
import io.confluent.kafka.schemaregistry.avro.AvroSchema
import io.confluent.kafka.schemaregistry.testutil.MockSchemaRegistry
import org.apache.avro.Schema
import org.apache.kafka.clients.admin.AdminClient
import org.apache.kafka.clients.admin.NewTopic
import org.junit.jupiter.api.Tag
import org.springframework.boot.resttestclient.autoconfigure.AutoConfigureTestRestTemplate
import org.springframework.boot.test.context.SpringBootTest
import org.springframework.boot.testcontainers.service.connection.ServiceConnection
import org.springframework.test.context.ActiveProfiles
import org.springframework.test.context.DynamicPropertyRegistry
import org.springframework.test.context.DynamicPropertySource
import org.testcontainers.kafka.ConfluentKafkaContainer
import org.testcontainers.postgresql.PostgreSQLContainer
import org.testcontainers.utility.DockerImageName
import tools.jackson.databind.JsonNode
import tools.jackson.databind.ObjectMapper
import tools.jackson.databind.node.ObjectNode

/**
 * Base for integration tests: real PostgreSQL (Flyway) and Kafka (Testcontainers), and an
 * in-memory Schema Registry scope holding the reply schemas in their contract form, as the
 * pipeline registers them before deployment.
 */
@Tag("integration")
@ActiveProfiles("test")
@AutoConfigureTestRestTemplate
@SpringBootTest(webEnvironment = SpringBootTest.WebEnvironment.RANDOM_PORT)
abstract class PaymentIntegrationTest {

    companion object {
        const val REGISTRY_SCOPE = "payment-service-it"
        const val REPLY_TOPIC = "cf.payment.events.v1"

        // Started once for all test classes (singleton containers): restarting a stopped
        // KafkaContainer instance between classes does not work.
        @ServiceConnection
        @JvmStatic
        val postgres = PostgreSQLContainer("postgres:16.4-alpine").apply { start() }

        @ServiceConnection
        @JvmStatic
        val kafka = ConfluentKafkaContainer(DockerImageName.parse("confluentinc/cp-kafka:7.5.0")).apply { start() }

        @JvmStatic
        @DynamicPropertySource
        fun registry(registry: DynamicPropertyRegistry) {
            val client = MockSchemaRegistry.getClientForScope(REGISTRY_SCOPE)
            listOf(PaymentAuthorized.getClassSchema(), PaymentFailed.getClassSchema(), PaymentVoided.getClassSchema(), PaymentRefunded.getClassSchema()).forEach { s ->
                val subject = "$REPLY_TOPIC-${s.fullName}"
                if (client.allSubjects.none { it == subject }) client.register(subject, AvroSchema(contractForm(s)))
            }
            registry.add("commerceflow.schema-registry.url") { "mock://$REGISTRY_SCOPE" }
            // topics exist before the listener subscribes (as infrastructure/kafka/create-topics.sh does)
            AdminClient.create(mapOf<String, Any>("bootstrap.servers" to kafka.bootstrapServers)).use { admin ->
                val existing = admin.listTopics().names().get()
                val wanted = listOf(
                    "cf.payment.commands.v1", "cf.payment.commands.v1.payment-service.dlt",
                    "cf.order.events.v1", "cf.order.events.v1.payment-service.dlt",
                ).filterNot { it in existing }
                if (wanted.isNotEmpty()) admin.createTopics(wanted.map { NewTopic(it, 3, 1.toShort()) }).all().get()
            }
        }

        /** The schema as registered from contracts/ (no Java-only "avro.java.string" properties). */
        fun contractForm(schema: Schema): String {
            fun strip(node: JsonNode) {
                if (node is ObjectNode) node.remove("avro.java.string")
                node.forEach(::strip)
            }
            return ObjectMapper().readTree(schema.toString()).also(::strip).toString()
        }
    }
}

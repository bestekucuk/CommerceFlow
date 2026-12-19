package com.commerceflow.ordering.support

import com.commerceflow.events.inventory.ReleaseInventory
import com.commerceflow.events.inventory.ReserveInventory
import com.commerceflow.events.order.OrderConfirmed
import com.commerceflow.events.order.OrderCreated
import com.commerceflow.events.order.OrderRejected
import com.commerceflow.events.payment.AuthorizePayment
import com.commerceflow.events.payment.VoidPayment
import com.commerceflow.ordering.application.Quote
import com.commerceflow.ordering.application.QuoteClient
import com.commerceflow.ordering.domain.Money
import tools.jackson.databind.JsonNode
import tools.jackson.databind.ObjectMapper
import tools.jackson.databind.node.ObjectNode
import io.confluent.kafka.schemaregistry.avro.AvroSchema
import io.confluent.kafka.schemaregistry.testutil.MockSchemaRegistry
import org.apache.avro.Schema
import org.apache.kafka.clients.admin.AdminClient
import org.apache.kafka.clients.admin.NewTopic
import org.junit.jupiter.api.Tag
import org.springframework.boot.resttestclient.autoconfigure.AutoConfigureTestRestTemplate
import org.springframework.boot.test.context.SpringBootTest
import org.springframework.boot.test.context.TestConfiguration
import org.springframework.boot.testcontainers.service.connection.ServiceConnection
import org.springframework.context.annotation.Bean
import org.springframework.context.annotation.Import
import org.springframework.context.annotation.Primary
import org.springframework.test.context.DynamicPropertyRegistry
import org.springframework.test.context.DynamicPropertySource
import org.testcontainers.kafka.ConfluentKafkaContainer
import org.testcontainers.postgresql.PostgreSQLContainer
import org.testcontainers.utility.DockerImageName
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap

/**
 * Base for integration tests: PostgreSQL and Kafka (Testcontainers, started once for all
 * classes), an in-memory Schema Registry scope holding the produced schemas in their
 * contract form, and a stub pricing client whose quotes the tests define.
 */
@Tag("integration")
@AutoConfigureTestRestTemplate
@SpringBootTest(webEnvironment = SpringBootTest.WebEnvironment.RANDOM_PORT, properties = [
    "commerceflow.saga.step-timeout=PT3S", "commerceflow.saga.compensation-retry=PT3S", "commerceflow.saga.poll-interval=PT0.5S",
])
@Import(OrderIntegrationTest.StubPricing::class)
abstract class OrderIntegrationTest {

    @TestConfiguration
    class StubPricing {
        @Bean
        @Primary
        fun stubQuotes(): QuoteClient = QuoteClient { id -> QUOTES[id] }
    }

    companion object {
        const val REGISTRY_SCOPE = "order-service-it"
        val QUOTES = ConcurrentHashMap<UUID, Quote>()

        fun quote(vararg lines: Pair<String, Int>, unitMinor: Long = 129_900, expired: Boolean = false): UUID {
            val id = UUID.randomUUID()
            val ls = lines.map { (sku, q) -> Quote.Line(sku, q, Money(unitMinor, "TRY")) }
            QUOTES[id] = Quote(id, ls, Money(ls.sumOf { it.unitPrice.amountMinor * it.quantity }, "TRY"), expired)
            return id
        }

        @ServiceConnection
        @JvmStatic
        val postgres = PostgreSQLContainer("postgres:16.4-alpine").apply { start() }

        // KRaft mode, as in Compose
        @ServiceConnection
        @JvmStatic
        val kafka = ConfluentKafkaContainer(DockerImageName.parse("confluentinc/cp-kafka:7.5.0")).apply { start() }

        @JvmStatic
        @DynamicPropertySource
        fun registry(registry: DynamicPropertyRegistry) {
            val client = MockSchemaRegistry.getClientForScope(REGISTRY_SCOPE)
            mapOf(
                "cf.order.events.v1" to listOf(OrderCreated.getClassSchema(), OrderConfirmed.getClassSchema(), OrderRejected.getClassSchema()),
                "cf.inventory.commands.v1" to listOf(ReserveInventory.getClassSchema(), ReleaseInventory.getClassSchema()),
                "cf.payment.commands.v1" to listOf(AuthorizePayment.getClassSchema(), VoidPayment.getClassSchema()),
            ).forEach { (topic, schemas) ->
                schemas.forEach { s ->
                    val subject = "$topic-${s.fullName}"
                    if (client.allSubjects.none { it == subject }) client.register(subject, AvroSchema(contractForm(s)))
                }
            }
            TestTokens.register(registry)
            registry.add("commerceflow.schema-registry.url") { "mock://$REGISTRY_SCOPE" }
            AdminClient.create(mapOf<String, Any>("bootstrap.servers" to kafka.bootstrapServers)).use { admin ->
                val existing = admin.listTopics().names().get()
                val wanted = listOf("cf.inventory.events.v1", "cf.payment.events.v1",
                    "cf.inventory.events.v1.order-service.dlt", "cf.payment.events.v1.order-service.dlt").filterNot { it in existing }
                if (wanted.isNotEmpty()) admin.createTopics(wanted.map { NewTopic(it, 3, 1.toShort()) }).all().get()
            }
        }

        fun contractForm(schema: Schema): String {
            fun strip(node: JsonNode) {
                if (node is ObjectNode) node.remove("avro.java.string")
                node.forEach(::strip)
            }
            return ObjectMapper().readTree(schema.toString()).also(::strip).toString()
        }
    }
}

package com.commerceflow.customer.support

import com.commerceflow.events.customer.CustomerContactChanged
import com.commerceflow.events.customer.CustomerRegistered
import io.confluent.kafka.schemaregistry.avro.AvroSchema
import io.confluent.kafka.schemaregistry.testutil.MockSchemaRegistry
import org.apache.avro.Schema
import org.junit.jupiter.api.Tag
import org.springframework.boot.resttestclient.autoconfigure.AutoConfigureTestRestTemplate
import org.springframework.boot.test.context.SpringBootTest
import org.springframework.boot.testcontainers.service.connection.ServiceConnection
import org.springframework.test.context.DynamicPropertyRegistry
import org.springframework.test.context.DynamicPropertySource
import org.testcontainers.postgresql.PostgreSQLContainer
import tools.jackson.databind.JsonNode
import tools.jackson.databind.ObjectMapper
import tools.jackson.databind.node.ObjectNode

/** Real PostgreSQL migrated by Flyway, an in-memory Schema Registry that holds the contracts, test tokens. */
@Tag("integration")
@AutoConfigureTestRestTemplate
@SpringBootTest(webEnvironment = SpringBootTest.WebEnvironment.RANDOM_PORT)
abstract class CustomerIntegrationTest {

    companion object {
        private const val SCOPE = "customer-service-it"
        const val REGISTRY = "mock://$SCOPE"

        // one for all test classes; Testcontainers removes it when the JVM ends
        @ServiceConnection
        @JvmStatic
        val postgres = PostgreSQLContainer("postgres:16.4-alpine").apply { start() }

        @JvmStatic
        @DynamicPropertySource
        fun environment(registry: DynamicPropertyRegistry) {
            val client = MockSchemaRegistry.getClientForScope(SCOPE)
            listOf(CustomerRegistered.getClassSchema(), CustomerContactChanged.getClassSchema()).forEach {
                client.register("cf.customer.events.v1-${it.fullName}", AvroSchema(contract(it)))
            }
            registry.add("commerceflow.schema-registry.url") { REGISTRY }
            TestTokens.register(registry)
        }

        /** The schema as the pipeline registers it: without the generator's Java properties. */
        private fun contract(schema: Schema): String {
            fun strip(node: JsonNode) {
                (node as? ObjectNode)?.remove("avro.java.string")
                node.forEach(::strip)
            }
            return ObjectMapper().readTree(schema.toString()).also(::strip).toString()
        }
    }
}

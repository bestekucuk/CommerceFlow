package com.commerceflow.customer

import com.commerceflow.customer.application.CustomerEvent
import com.commerceflow.customer.application.CustomerEventPublisher
import com.commerceflow.customer.presentation.BodyLimit
import com.commerceflow.customer.support.CustomerIntegrationTest
import com.commerceflow.customer.support.TestTokens
import com.commerceflow.events.customer.CustomerContactChanged
import com.commerceflow.events.customer.CustomerRegistered
import io.confluent.kafka.serializers.KafkaAvroDeserializer
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import org.springframework.beans.factory.annotation.Autowired
import org.springframework.beans.factory.annotation.Qualifier
import org.springframework.boot.resttestclient.TestRestTemplate
import org.springframework.boot.test.context.TestConfiguration
import org.springframework.context.annotation.Bean
import org.springframework.context.annotation.Import
import org.springframework.context.annotation.Primary
import org.springframework.http.HttpEntity
import org.springframework.http.HttpHeaders
import org.springframework.http.HttpMethod
import org.springframework.http.MediaType
import org.springframework.http.ResponseEntity
import org.springframework.jdbc.core.simple.JdbcClient
import tools.jackson.databind.JsonNode
import java.net.URI
import java.net.http.HttpClient
import java.net.http.HttpRequest
import java.net.http.HttpRequest.BodyPublishers
import java.net.http.HttpResponse.BodyHandlers
import java.time.Instant
import java.util.UUID
import java.util.concurrent.Callable
import java.util.concurrent.Executors

@Import(CustomerApiIT.OutboxFailure::class)
class CustomerApiIT : CustomerIntegrationTest() {

    @Autowired lateinit var http: TestRestTemplate
    @Autowired lateinit var jdbc: JdbcClient
    @Autowired lateinit var outboxFailure: OutboxFailure

    /** The real outbox, which can be told to fail after it wrote the row. */
    @TestConfiguration
    class OutboxFailure {
        @Volatile var on = false

        @Bean
        @Primary
        fun failingEvents(@Qualifier("customerEvents") real: CustomerEventPublisher) = object : CustomerEventPublisher {
            override fun publish(event: CustomerEvent, correlationId: String) {
                real.publish(event, correlationId)
                check(!on) { "simulated failure" }
            }
        }
    }

    private val ada = UUID.randomUUID()
    private val me = "/v1/customers/me"

    private fun call(method: HttpMethod, path: String, body: Any? = null, who: UUID = ada, email: String? = "ada@example.com", at: Instant = Instant.now()): ResponseEntity<JsonNode> {
        val headers = HttpHeaders().apply {
            setBearerAuth(TestTokens.token("customer", subject = who.toString(), email = email, issuedAt = at))
            set("X-Correlation-Id", "corr-1")
            if (body != null) contentType = MediaType.APPLICATION_JSON
        }
        return http.exchange(path, method, HttpEntity(body, headers), JsonNode::class.java)
    }

    private fun <T> atOnce(times: Int, action: (Int) -> T): List<T> {
        val pool = Executors.newFixedThreadPool(times)
        return try {
            pool.invokeAll(List(times) { Callable { action(it) } }).map { it.get() }
        } finally {
            pool.shutdown()
        }
    }

    private fun address(line1: String, vararg more: Pair<String, Any?>) =
        mapOf("name" to "Ada Lovelace", "line1" to line1, "city" to "Istanbul", "postalCode" to "34430", "country" to "TR") + more

    private fun outbox(who: UUID = ada): List<Any> {
        val reader = KafkaAvroDeserializer().apply { configure(mapOf("schema.registry.url" to REGISTRY, "specific.avro.reader" to true), false) }
        return jdbc.sql("SELECT payload FROM outbox WHERE aggregate_id = :id AND aggregate_type = 'customer' AND topic = 'cf.customer.events.v1' ORDER BY occurred_at")
            .param("id", who.toString()).query { rs, _ -> reader.deserialize("cf.customer.events.v1", rs.getBytes(1)) }.list()
    }

    @Test
    fun `first sign-in registers, later ones follow the e-mail`() {
        val t = Instant.now().minusSeconds(60)
        assertThat(call(HttpMethod.GET, me).statusCode.value()).isEqualTo(404)

        val created = call(HttpMethod.POST, me, at = t)
        assertThat(created.statusCode.value()).isEqualTo(201)
        assertThat(created.headers.cacheControl).isEqualTo("no-store")
        assertThat(created.body!!["id"].asString()).isEqualTo(ada.toString())
        assertThat(call(HttpMethod.POST, me, at = t.plusSeconds(1)).statusCode.value()).isEqualTo(200)
        call(HttpMethod.POST, me, email = "new@example.com", at = t.plusSeconds(20))
        call(HttpMethod.POST, me, email = "ada@example.com", at = t.plusSeconds(10)) // an older token, still valid
        assertThat(call(HttpMethod.GET, me).body!!["email"].asString()).isEqualTo("new@example.com")

        val (first, second) = outbox().also { assertThat(it).hasSize(2) }
        first as CustomerRegistered
        assertThat(first.payload.customerId).isEqualTo(ada)
        assertThat(first.payload.email).isEqualTo("ada@example.com")
        assertThat(first.metadata.eventType).isEqualTo("CustomerRegistered")
        assertThat(first.metadata.aggregateId).isEqualTo(ada.toString())
        assertThat(first.metadata.correlationId).isEqualTo("corr-1")
        assertThat(first.metadata.producer).isEqualTo("customer-service")
        assertThat((second as CustomerContactChanged).payload.email).isEqualTo("new@example.com")
    }

    @Test
    fun `concurrent first sign-ins register once`() {
        val codes = atOnce(8) { call(HttpMethod.POST, me).statusCode.value() }
        assertThat(codes.sorted()).isEqualTo(List(7) { 200 } + 201)
        assertThat(outbox()).hasSize(1)
    }

    @Test
    fun `a failure after the outbox write leaves nothing behind`() {
        outboxFailure.on = true
        try {
            assertThat(call(HttpMethod.POST, me).statusCode.value()).isEqualTo(500)
        } finally {
            outboxFailure.on = false
        }
        assertThat(call(HttpMethod.GET, me).statusCode.value()).isEqualTo(404)
        assertThat(outbox()).isEmpty()
    }

    @Test
    fun `addresses added at the same time are all kept`() {
        call(HttpMethod.POST, me)
        val codes = atOnce(8) { call(HttpMethod.POST, "$me/addresses", address("Home $it")).statusCode.value() }
        assertThat(codes).containsOnly(201)
        val book = call(HttpMethod.GET, me).body!!["addresses"].toList()
        assertThat(book.map { it["line1"].asString() }).containsExactlyInAnyOrderElementsOf((0 until 8).map { "Home $it" })
        assertThat(book.count { it["isDefault"].asBoolean() }).isEqualTo(1)
    }

    @Test
    fun `profile and addresses can be edited without any event`() {
        call(HttpMethod.POST, me)
        val profile = call(HttpMethod.PUT, me, mapOf("fullName" to " Ada Lovelace ", "phone" to "+90 212 000 00 00")).body!!
        assertThat(profile["fullName"].asString()).isEqualTo("Ada Lovelace")

        val home = call(HttpMethod.POST, "$me/addresses", address("Home 1")).also { assertThat(it.statusCode.value()).isEqualTo(201) }.body!!["id"].asString()
        val work = call(HttpMethod.POST, "$me/addresses", address("Work 1", "line2" to "Floor 2", "isDefault" to true)).body!!["id"].asString()
        assertThat(call(HttpMethod.PUT, "$me/addresses/$home", address("Home 2")).body!!["line1"].asString()).isEqualTo("Home 2")
        fun book() = call(HttpMethod.GET, me).body!!["addresses"].toList().map { Triple(it["id"].asString(), it["line1"].asString(), it["isDefault"].asBoolean()) }
        assertThat(book()).containsExactly(Triple(home, "Home 2", false), Triple(work, "Work 1", true))
        assertThat(call(HttpMethod.DELETE, "$me/addresses/$work").statusCode.value()).isEqualTo(204)
        assertThat(book()).containsExactly(Triple(home, "Home 2", true))
        assertThat(outbox()).hasSize(1) // the registration only: addresses and names are nobody else's business
    }

    @Test
    fun `a customer cannot reach another customer's address`() {
        val eve = UUID.randomUUID()
        call(HttpMethod.POST, me)
        call(HttpMethod.POST, me, who = eve, email = "eve@example.com")
        val id = call(HttpMethod.POST, "$me/addresses", address("Home 1")).body!!["id"].asString()

        assertThat(call(HttpMethod.PUT, "$me/addresses/$id", address("Stolen"), who = eve).statusCode.value()).isEqualTo(404)
        assertThat(call(HttpMethod.DELETE, "$me/addresses/$id", who = eve).statusCode.value()).isEqualTo(404)
        assertThat(call(HttpMethod.GET, me, who = eve).body!!["addresses"].size()).isZero()
        assertThat(call(HttpMethod.GET, me).body!!["addresses"][0]["line1"].asString()).isEqualTo("Home 1")
    }

    @Test
    fun `large bodies are refused, with and without a length`() {
        call(HttpMethod.POST, me)
        val body = "{\"fullName\":\"${"x".repeat(BodyLimit.MAX_BYTES)}\"}".toByteArray()
        val token = TestTokens.token("customer", subject = ada.toString())
        HttpClient.newHttpClient().let { client ->
            listOf(BodyPublishers.ofByteArray(body), BodyPublishers.ofInputStream { body.inputStream() }).forEach { publisher ->
                val request = HttpRequest.newBuilder(URI.create(http.rootUri + me)).header("Authorization", "Bearer $token")
                    .header("Content-Type", "application/json").PUT(publisher).build()
                val response = client.send(request, BodyHandlers.ofString())
                assertThat(response.statusCode()).isEqualTo(413)
                assertThat(response.body()).contains("/too-large")
            }
        }
    }

    @Test
    fun `bad input is a problem and changes nothing`() {
        assertThat(call(HttpMethod.POST, me, email = null).body!!["type"].asString()).endsWith("/email-missing")
        assertThat(call(HttpMethod.PUT, me, mapOf("fullName" to "x")).statusCode.value()).isEqualTo(404)
        call(HttpMethod.POST, me)
        assertThat(call(HttpMethod.POST, "$me/addresses", mapOf("name" to "Ada")).statusCode.value()).isEqualTo(400)
        assertThat(call(HttpMethod.POST, "$me/addresses", address("Home", "country" to "Turkey")).statusCode.value()).isEqualTo(422)
        listOf(call(HttpMethod.PUT, "$me/addresses/not-a-uuid", address("Home")), call(HttpMethod.PUT, me, "[not-a-uuid")).forEach {
            assertThat(it.statusCode.value()).isEqualTo(400)
            assertThat(it.body!!["type"].asString()).endsWith("/invalid-request")
            assertThat(it.body!!["correlationId"].asString()).isEqualTo("corr-1")
            assertThat(it.body!!["detail"].asString()).isEqualTo("Malformed request body or parameter") // does not repeat the input
        }
        val phone = call(HttpMethod.PUT, me, mapOf("phone" to "secret-value"))
        assertThat(phone.statusCode.value()).isEqualTo(422)
        assertThat(phone.body.toString()).doesNotContain("secret-value")
        assertThat(call(HttpMethod.GET, me).body!!["addresses"].size()).isZero()
    }
}

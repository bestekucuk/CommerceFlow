package com.commerceflow.ordering

import com.commerceflow.events.common.EventMetadata
import com.commerceflow.events.inventory.StockReleased
import com.commerceflow.events.inventory.StockReleasedPayload
import com.commerceflow.events.inventory.StockReservationFailed
import com.commerceflow.events.inventory.StockReservationFailedPayload
import com.commerceflow.events.inventory.StockReserved
import com.commerceflow.events.inventory.StockReservedPayload
import com.commerceflow.events.inventory.ReservedLine
import com.commerceflow.events.inventory.ReleaseReason
import com.commerceflow.events.inventory.StockFailureReason
import com.commerceflow.events.payment.PaymentAuthorized
import com.commerceflow.events.payment.PaymentAuthorizedPayload
import com.commerceflow.events.payment.PaymentFailed
import com.commerceflow.events.payment.PaymentFailedPayload
import com.commerceflow.events.payment.PaymentFailureReason
import com.commerceflow.events.payment.PaymentVoided
import com.commerceflow.events.payment.PaymentVoidedPayload
import com.commerceflow.events.common.Money as MoneyRecord
import com.commerceflow.ordering.support.OrderIntegrationTest
import com.commerceflow.ordering.support.TestTokens
import io.confluent.kafka.serializers.KafkaAvroDeserializer
import io.confluent.kafka.serializers.KafkaAvroSerializer
import org.apache.avro.specific.SpecificRecord
import org.apache.kafka.clients.producer.KafkaProducer
import org.apache.kafka.clients.producer.ProducerRecord
import org.apache.kafka.common.serialization.ByteArraySerializer
import org.apache.kafka.common.serialization.StringSerializer
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import org.springframework.beans.factory.annotation.Autowired
import org.springframework.boot.resttestclient.TestRestTemplate
import org.springframework.http.HttpEntity
import org.springframework.http.HttpHeaders
import org.springframework.http.HttpMethod
import org.springframework.http.HttpStatus
import org.springframework.http.MediaType
import org.springframework.jdbc.core.JdbcTemplate
import java.time.Duration
import java.time.Instant
import java.time.temporal.ChronoUnit
import java.util.UUID
import java.util.concurrent.Executors

/** The saga over real Kafka and PostgreSQL; the test plays inventory and payment. */
class OrderSagaIT : OrderIntegrationTest() {

    @Autowired lateinit var http: TestRestTemplate
    @Autowired lateinit var jdbc: JdbcTemplate

    private val registry = "mock://$REGISTRY_SCOPE"
    private val replySerializer = KafkaAvroSerializer().apply {
        configure(mapOf("schema.registry.url" to registry, "auto.register.schemas" to true,
            "value.subject.name.strategy" to "io.confluent.kafka.serializers.subject.TopicRecordNameStrategy"), false)
    }
    private val outboxDeserializer = KafkaAvroDeserializer().apply {
        configure(mapOf("schema.registry.url" to registry, "specific.avro.reader" to true), false)
    }

    // ------------------------------------------------------------------ helpers

    private fun place(quoteId: UUID, key: String = "it-" + UUID.randomUUID().toString().take(12), token: String? = null) = http.postForEntity(
        "/v1/orders",
        HttpEntity("""{"quoteId":"$quoteId","email":"ada@example.com","shippingAddress":{"name":"Ada","line1":"Istiklal 1","city":"Istanbul","postalCode":"34430","country":"TR"}}""",
            HttpHeaders().apply { contentType = MediaType.APPLICATION_JSON; set("Idempotency-Key", key); token?.let(::setBearerAuth) }),
        Map::class.java,
    )

    private fun meta(type: String, order: UUID) = EventMetadata.newBuilder()
        .setEventId(UUID.randomUUID()).setEventType(type).setAggregateType("test").setAggregateId(order.toString())
        .setOccurredAt(Instant.now().truncatedTo(ChronoUnit.MILLIS)).setSchemaVersion(1).setCorrelationId(order.toString())
        .setCausationId(null).setProducer("test").build()

    private fun reply(topic: String, order: UUID, record: SpecificRecord) {
        val m = record.get(0) as EventMetadata
        KafkaProducer(mapOf<String, Any>("bootstrap.servers" to kafka.bootstrapServers), StringSerializer(), ByteArraySerializer()).use { p ->
            val r = ProducerRecord(topic, order.toString(), replySerializer.serialize(topic, record))
            r.headers().add("eventType", m.eventType.toByteArray()).add("id", m.eventId.toString().toByteArray())
            p.send(r).get()
        }
    }

    private fun stockReserved(order: UUID) = reply("cf.inventory.events.v1", order, StockReserved.newBuilder().setMetadata(meta("StockReserved", order))
        .setPayload(StockReservedPayload.newBuilder().setOrderId(order).setReservationId(UUID.randomUUID())
            .setLines(listOf(ReservedLine.newBuilder().setSku("SHOE-42").setQuantity(1).build()))
            .setExpiresAt(Instant.now().plusSeconds(900).truncatedTo(ChronoUnit.MILLIS)).build()).build())

    private fun stockFailed(order: UUID) = reply("cf.inventory.events.v1", order, StockReservationFailed.newBuilder().setMetadata(meta("StockReservationFailed", order))
        .setPayload(StockReservationFailedPayload.newBuilder().setOrderId(order).setReason(StockFailureReason.INSUFFICIENT_STOCK).setUnavailable(listOf()).build()).build())

    private fun stockReleased(order: UUID) = reply("cf.inventory.events.v1", order, StockReleased.newBuilder().setMetadata(meta("StockReleased", order))
        .setPayload(StockReleasedPayload.newBuilder().setOrderId(order).setReservationId(null).setReason(ReleaseReason.SAGA_COMPENSATION).build()).build())

    private fun paymentAuthorized(order: UUID) = reply("cf.payment.events.v1", order, PaymentAuthorized.newBuilder().setMetadata(meta("PaymentAuthorized", order))
        .setPayload(PaymentAuthorizedPayload.newBuilder().setOrderId(order).setPaymentId(UUID.randomUUID())
            .setAmount(MoneyRecord.newBuilder().setAmountMinor(129_900).setCurrency("TRY").build())
            .setProviderReference("fake").setAuthorizedAt(Instant.now().truncatedTo(ChronoUnit.MILLIS)).build()).build())

    private fun paymentFailed(order: UUID) = reply("cf.payment.events.v1", order, PaymentFailed.newBuilder().setMetadata(meta("PaymentFailed", order))
        .setPayload(PaymentFailedPayload.newBuilder().setOrderId(order).setPaymentId(UUID.randomUUID()).setReason(PaymentFailureReason.DECLINED).build()).build())

    private fun paymentVoided(order: UUID) = reply("cf.payment.events.v1", order, PaymentVoided.newBuilder().setMetadata(meta("PaymentVoided", order))
        .setPayload(PaymentVoidedPayload.newBuilder().setOrderId(order).setPaymentId(null).build()).build())

    private fun outboxTypes(order: UUID): List<String> =
        jdbc.queryForList("SELECT type FROM outbox WHERE aggregate_id = ? ORDER BY occurred_at, type", String::class.java, order.toString())

    private fun get(path: String, token: String?) =
        http.exchange(path, HttpMethod.GET, HttpEntity<Void>(HttpHeaders().apply { token?.let(::setBearerAuth) }), Map::class.java)

    private fun status(order: UUID) = http.getForEntity("/v1/orders/$order", Map::class.java).body!!

    /** The saga's current step runs out of time now; the deadline job (polling every 0.5 s) picks it up. */
    private fun passDeadline(order: UUID) =
        assertThat(jdbc.update("UPDATE saga SET deadline = now() - interval '1 second' WHERE order_id = ? AND deadline IS NOT NULL", order)).isEqualTo(1)

    private fun await(what: String, seconds: Long = 60, cond: () -> Boolean) {
        val deadline = System.nanoTime() + Duration.ofSeconds(seconds).toNanos()
        while (System.nanoTime() < deadline) {
            if (cond()) return
            Thread.sleep(200)
        }
        throw AssertionError("timed out waiting for $what")
    }

    // ------------------------------------------------------------------ tests

    @Test
    fun `happy path - order confirmed after stock and payment`() {
        val created = place(quote("SHOE-42" to 1))
        assertThat(created.statusCode).isEqualTo(HttpStatus.ACCEPTED)
        val order = UUID.fromString(created.body!!["orderId"] as String)
        assertThat(created.body!!["status"]).isEqualTo("PENDING")
        assertThat(outboxTypes(order)).containsExactlyInAnyOrder("OrderCreated", "ReserveInventory")

        // the ReserveInventory payload is decodable with the registered schema and carries the quote's lines
        val payload = jdbc.queryForObject("SELECT payload FROM outbox WHERE aggregate_id = ? AND type = 'ReserveInventory'", ByteArray::class.java, order.toString())
        val reserve = outboxDeserializer.deserialize("cf.inventory.commands.v1", payload) as com.commerceflow.events.inventory.ReserveInventory
        assertThat(reserve.payload.lines.map { it.sku to it.quantity }).containsExactly("SHOE-42" to 1)
        assertThat(reserve.metadata.correlationId).isEqualTo(order.toString())

        stockReserved(order)
        await("AuthorizePayment") { "AuthorizePayment" in outboxTypes(order) }
        paymentAuthorized(order)
        await("CONFIRMED") { status(order)["status"] == "CONFIRMED" }
        assertThat(outboxTypes(order)).contains("OrderConfirmed")
    }

    @Test
    fun `out of stock - rejected without compensation`() {
        val order = UUID.fromString(place(quote("SHOE-42" to 5)).body!!["orderId"] as String)
        stockFailed(order)
        await("REJECTED") { status(order)["status"] == "REJECTED" }
        assertThat(status(order)["rejectionReason"]).isEqualTo("OUT_OF_STOCK")
        assertThat(outboxTypes(order)).doesNotContain("ReleaseInventory", "AuthorizePayment")
    }

    @Test
    fun `payment declined - stock released, then rejected`() {
        val order = UUID.fromString(place(quote("SHOE-42" to 1)).body!!["orderId"] as String)
        stockReserved(order)
        await("AuthorizePayment") { "AuthorizePayment" in outboxTypes(order) }
        paymentFailed(order)
        await("ReleaseInventory") { "ReleaseInventory" in outboxTypes(order) }
        assertThat(status(order)["status"]).isEqualTo("PENDING") // compensating
        stockReleased(order)
        await("REJECTED") { status(order)["status"] == "REJECTED" }
        assertThat(status(order)["rejectionReason"]).isEqualTo("PAYMENT_FAILED")
    }

    @Test
    fun `payment timeout - void and release, late authorization ignored, rejected after both acknowledgements`() {
        val order = UUID.fromString(place(quote("SHOE-42" to 1)).body!!["orderId"] as String)
        stockReserved(order)
        await("AuthorizePayment") { "AuthorizePayment" in outboxTypes(order) }
        passDeadline(order)
        await("compensation after the payment deadline") { outboxTypes(order).containsAll(listOf("VoidPayment", "ReleaseInventory")) }
        paymentAuthorized(order) // late
        stockReleased(order)
        paymentVoided(order)
        await("REJECTED") { status(order)["status"] == "REJECTED" }
        assertThat(status(order)["rejectionReason"]).isEqualTo("TIMEOUT")
        assertThat(outboxTypes(order)).doesNotContain("OrderConfirmed")
    }

    @Test
    fun `duplicate replies have one effect`() {
        val order = UUID.fromString(place(quote("SHOE-42" to 1)).body!!["orderId"] as String)
        val r = StockReserved.newBuilder().setMetadata(meta("StockReserved", order))
            .setPayload(StockReservedPayload.newBuilder().setOrderId(order).setReservationId(UUID.randomUUID())
                .setLines(listOf()).setExpiresAt(Instant.now().truncatedTo(ChronoUnit.MILLIS)).build()).build()
        repeat(3) { reply("cf.inventory.events.v1", order, r) }
        await("AuthorizePayment") { "AuthorizePayment" in outboxTypes(order) }
        Thread.sleep(1500)
        assertThat(outboxTypes(order).count { it == "AuthorizePayment" }).isEqualTo(1)
    }

    @Test
    fun `stock hold expired while awaiting payment - voided and rejected, never confirmed`() {
        val order = UUID.fromString(place(quote("SHOE-42" to 1)).body!!["orderId"] as String)
        stockReserved(order)
        await("AuthorizePayment") { "AuthorizePayment" in outboxTypes(order) }
        stockReleased(order) // unprompted, as inventory's expiry loop sends it
        await("VoidPayment") { "VoidPayment" in outboxTypes(order) }
        paymentAuthorized(order)
        paymentVoided(order)
        await("REJECTED") { status(order)["status"] == "REJECTED" }
        assertThat(outboxTypes(order)).doesNotContain("OrderConfirmed")
    }

    @Test
    fun `one saga that cannot be advanced does not stop the timeouts of others`() {
        val broken = UUID.fromString(place(quote("SHOE-42" to 1)).body!!["orderId"] as String)
        // contradictory row: the order can no longer be loaded
        jdbc.update("UPDATE orders SET total_minor = total_minor + 1 WHERE id = ?", broken)
        jdbc.update("UPDATE saga SET deadline = now() - interval '1 hour' WHERE order_id = ?", broken)
        val healthy = UUID.fromString(place(quote("SHOE-42" to 1)).body!!["orderId"] as String)
        passDeadline(healthy)
        await("the healthy saga's stock timeout") { "ReleaseInventory" in outboxTypes(healthy) }
        assertThat(outboxTypes(broken)).doesNotContain("ReleaseInventory")
        assertThat(jdbc.queryForObject("SELECT deadline > now() FROM saga WHERE order_id = ?", Boolean::class.java, broken)).isTrue()
        jdbc.update("UPDATE orders SET total_minor = total_minor - 1 WHERE id = ?", broken)
    }

    @Test
    fun `unanswered compensations are sent again`() {
        val order = UUID.fromString(place(quote("SHOE-42" to 1)).body!!["orderId"] as String)
        passDeadline(order)
        await("second ReleaseInventory") { outboxTypes(order).count { it == "ReleaseInventory" } >= 2 }
        stockReleased(order)
        await("REJECTED") { status(order)["status"] == "REJECTED" }
        assertThat(status(order)["rejectionReason"]).isEqualTo("TIMEOUT")
    }

    @Test
    fun `undecodable replies go to the dead-letter topic and do not block the partition`() {
        val order = UUID.fromString(place(quote("SHOE-42" to 1)).body!!["orderId"] as String)
        KafkaProducer(mapOf<String, Any>("bootstrap.servers" to kafka.bootstrapServers), StringSerializer(), ByteArraySerializer()).use { p ->
            val r = ProducerRecord("cf.inventory.events.v1", order.toString(), "not avro".toByteArray())
            r.headers().add("eventType", "StockReserved".toByteArray())
            p.send(r).get()
        }
        stockReserved(order)
        await("AuthorizePayment after the poison message") { "AuthorizePayment" in outboxTypes(order) }
        await("poison message in the DLT") {
            readAll("cf.inventory.events.v1.order-service.dlt").any { it.key() == order.toString() && String(it.value()!!) == "not avro" }
        }
    }

    @Test
    fun `concurrent requests with one key create one order`() {
        val q = quote("SHOE-42" to 1)
        val key = "race-" + UUID.randomUUID().toString().take(8)
        val pool = Executors.newFixedThreadPool(8)
        try {
            val results = (1..8).map { pool.submit<Map<*, *>> { place(q, key).let { assertThat(it.statusCode).isEqualTo(HttpStatus.ACCEPTED); it.body!! } } }.map { it.get() }
            assertThat(results.map { it["orderId"] }.toSet()).hasSize(1)
        } finally {
            pool.shutdown()
        }
        assertThat(jdbc.queryForObject("SELECT count(*) FROM orders WHERE idempotency_key = ?", Int::class.java, key)).isEqualTo(1)
    }

    @Test
    fun `idempotency key, quote problems and validation over HTTP`() {
        val q = quote("SHOE-42" to 1)
        val first = place(q, "same-key-0001")
        val again = place(q, "same-key-0001")
        assertThat(again.statusCode).isEqualTo(HttpStatus.ACCEPTED)
        assertThat(again.body!!["orderId"]).isEqualTo(first.body!!["orderId"])
        assertThat(place(quote("SHOE-43" to 1), "same-key-0001").statusCode).isEqualTo(HttpStatus.UNPROCESSABLE_CONTENT)

        assertThat(place(UUID.randomUUID()).body!!["type"]).isEqualTo("https://commerceflow.dev/problems/unknown-quote")
        assertThat(place(quote("SHOE-42" to 1, expired = true)).body!!["type"]).isEqualTo("https://commerceflow.dev/problems/quote-expired")
        assertThat(place(q, "bad key!").statusCode).isEqualTo(HttpStatus.BAD_REQUEST)
        assertThat(http.getForEntity("/v1/orders/${UUID.randomUUID()}", Map::class.java).statusCode).isEqualTo(HttpStatus.NOT_FOUND)

        val admin = TestTokens.token("order-admin")
        val page = get("/v1/orders?limit=2", admin).body!!
        assertThat(page["items"] as List<*>).hasSize(2)
        assertThat((page["items"] as List<*>).flatMap { (it as Map<*, *>).keys.map { k -> k.toString() } }).doesNotContain("email").contains("orderId")
        val hugeCursor = java.util.Base64.getUrlEncoder().encodeToString("99999999999999.0.${UUID.randomUUID()}".toByteArray())
        assertThat(get("/v1/orders?cursor=$hugeCursor", admin).statusCode).isEqualTo(HttpStatus.BAD_REQUEST)
        val next = get("/v1/orders?limit=2&cursor=${page["nextCursor"]}", admin)
        assertThat(next.statusCode).isEqualTo(HttpStatus.OK)
    }

    @Test
    fun `a signed-in customer owns the order - others get 404, the list shows only own orders, events carry the owner`() {
        val ada = UUID.randomUUID()
        val adaToken = TestTokens.token("customer", subject = ada.toString())
        val bobToken = TestTokens.token("customer")
        val ids = (1..3).map { UUID.fromString(place(quote("SHOE-42" to 1), token = adaToken).body!!["orderId"] as String) }
        place(quote("SHOE-42" to 1)) // a guest's

        assertThat(get("/v1/orders/${ids[0]}", adaToken).statusCode).isEqualTo(HttpStatus.OK)
        assertThat(get("/v1/orders/${ids[0]}", TestTokens.token("order-admin")).statusCode).isEqualTo(HttpStatus.OK)
        assertThat(get("/v1/orders/${ids[0]}", bobToken).statusCode).isEqualTo(HttpStatus.NOT_FOUND)
        assertThat(get("/v1/orders/${ids[0]}", null).statusCode).isEqualTo(HttpStatus.NOT_FOUND)

        fun listed(r: Map<*, *>) = (r["items"] as List<*>).map { UUID.fromString((it as Map<*, *>)["orderId"] as String) }
        val page = get("/v1/orders?limit=2", adaToken).body!!
        val rest = get("/v1/orders?limit=2&cursor=${page["nextCursor"]}", adaToken).body!!
        assertThat(listed(page) + listed(rest)).containsExactlyElementsOf(ids.reversed())
        assertThat(listed(get("/v1/orders", bobToken).body!!)).isEmpty()

        val payload = jdbc.queryForObject("SELECT payload FROM outbox WHERE aggregate_id = ? AND type = 'OrderCreated'", ByteArray::class.java, ids[0].toString())
        val created = outboxDeserializer.deserialize("cf.order.events.v1", payload) as com.commerceflow.events.order.OrderCreated
        assertThat(created.payload.customerId).isEqualTo(ada)
    }

    private fun listed(r: Map<*, *>) = (r["items"] as List<*>).map { UUID.fromString((it as Map<*, *>)["orderId"] as String) }

    /** Follows nextCursor to the end; every page must be full except the last. */
    private fun allPages(token: String, limit: Int): List<List<UUID>> {
        val pages = mutableListOf<List<UUID>>()
        var cursor: Any? = null
        do {
            val r = get("/v1/orders?limit=$limit" + (cursor?.let { "&cursor=$it" } ?: ""), token)
            assertThat(r.statusCode).isEqualTo(HttpStatus.OK)
            pages += listed(r.body!!)
            cursor = r.body!!["nextCursor"]
            assertThat(pages.size).isLessThan(500)
        } while (cursor != null)
        assertThat(pages.dropLast(1)).allMatch { it.size == limit }
        return pages
    }

    @Test
    fun `paging skips and repeats nothing when orders share a timestamp, and the last page says so`() {
        val token = TestTokens.token("customer", subject = UUID.randomUUID().toString())
        val own = (1..4).map { UUID.fromString(place(quote("SHOE-42" to 1), token = token).body!!["orderId"] as String) }
        val guest = UUID.fromString(place(quote("SHOE-42" to 1)).body!!["orderId"] as String)
        (own + guest).forEach { jdbc.update("UPDATE orders SET created_at = '2026-01-01T00:00:00.123456Z' WHERE id = ?", it) }
        // PostgreSQL orders uuids by their bytes, like their text form
        val newestFirst = own.sortedByDescending { it.toString() }

        assertThat(allPages(token, 1)).isEqualTo(newestFirst.map { listOf(it) })
        assertThat(allPages(token, 2)).isEqualTo(newestFirst.chunked(2)) // exactly full: no empty third page
        assertThat(allPages(token, 3)).isEqualTo(newestFirst.chunked(3))

        val everything = allPages(TestTokens.token("order-admin"), 7).flatten()
        assertThat(everything).doesNotHaveDuplicates().containsAll(own + guest)
        assertThat(everything.filter { it in own || it == guest }).isEqualTo((own + guest).sortedByDescending { it.toString() })

        // a cursor is only a position: with somebody else's, a customer still sees only own orders
        val foreign = get("/v1/orders?limit=1", token).body!!["nextCursor"]
        assertThat(listed(get("/v1/orders?cursor=$foreign", TestTokens.token("customer")).body!!)).isEmpty()
    }

    @Test
    fun `the list shows no personal data and survives an order that cannot be loaded`() {
        val token = TestTokens.token("customer", subject = UUID.randomUUID().toString())
        val healthy = UUID.fromString(place(quote("SHOE-42" to 1), token = token).body!!["orderId"] as String)
        val broken = UUID.fromString(place(quote("SHOE-42" to 3), token = token).body!!["orderId"] as String)
        jdbc.update("UPDATE orders SET total_minor = total_minor + 1, email = 'no longer valid' WHERE id = ?", broken)
        try {
            val body = get("/v1/orders", token).body!!
            assertThat(listed(body)).containsExactly(broken, healthy)
            val items = (body["items"] as List<*>).map { it as Map<*, *> }
            assertThat(items).allSatisfy {
                assertThat(it.keys.map(Any?::toString)).containsExactlyInAnyOrder("orderId", "status", "rejectionReason", "total", "itemCount", "createdAt", "updatedAt")
            }
            assertThat(items.map { it["itemCount"] }).containsExactly(3, 1)
            // stored data that breaks a rule is a server error, not the caller's mistake
            assertThat(get("/v1/orders/$broken", token).statusCode).isEqualTo(HttpStatus.INTERNAL_SERVER_ERROR)
        } finally {
            jdbc.update("UPDATE orders SET total_minor = total_minor - 1, email = 'ada@example.com' WHERE id = ?", broken)
        }
    }
}

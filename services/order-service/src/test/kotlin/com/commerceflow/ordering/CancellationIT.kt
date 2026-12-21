package com.commerceflow.ordering

import com.commerceflow.events.common.EventMetadata
import com.commerceflow.events.common.Money as MoneyRecord
import com.commerceflow.events.inventory.ReleaseReason
import com.commerceflow.events.inventory.StockReleased
import com.commerceflow.events.inventory.StockReleasedPayload
import com.commerceflow.events.order.Actor
import com.commerceflow.events.order.CancellationReason
import com.commerceflow.events.order.OrderCancellationRequested
import com.commerceflow.events.order.OrderCancelled
import com.commerceflow.events.payment.PaymentRefunded
import com.commerceflow.events.payment.PaymentRefundedPayload
import com.commerceflow.events.shipment.ShipmentCancelled
import com.commerceflow.events.shipment.ShipmentCancelledPayload
import com.commerceflow.events.shipment.ShipmentCreated
import com.commerceflow.events.shipment.ShipmentCreatedPayload
import com.commerceflow.events.shipment.ShipmentDispatched
import com.commerceflow.events.shipment.ShipmentDispatchedPayload
import com.commerceflow.ordering.domain.OrderRepository
import com.commerceflow.ordering.infrastructure.config.CancellationWatch
import com.commerceflow.ordering.infrastructure.outbox.OutboxSagaWriter
import io.opentelemetry.api.trace.Span
import io.opentelemetry.api.trace.SpanContext
import io.opentelemetry.api.trace.TraceFlags
import io.opentelemetry.api.trace.TraceState
import com.commerceflow.ordering.support.OrderIntegrationTest
import com.commerceflow.ordering.support.TestTokens
import io.confluent.kafka.serializers.KafkaAvroDeserializer
import io.confluent.kafka.serializers.KafkaAvroSerializer
import io.micrometer.core.instrument.MeterRegistry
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
import org.springframework.jdbc.core.JdbcTemplate
import java.time.Duration
import java.time.Instant
import java.time.temporal.ChronoUnit
import java.util.UUID
import java.util.concurrent.Executors

/**
 * Cancelling a confirmed order (ADR-0016) over real Kafka and PostgreSQL. The test plays shipping-service,
 * payment-service and inventory-service by sending their answers, and waits for the inbox row of the exact
 * event it sent: no sleeping, no guessing about time.
 */
class CancellationIT : OrderIntegrationTest() {

    @Autowired lateinit var http: TestRestTemplate
    @Autowired lateinit var jdbc: JdbcTemplate
    @Autowired lateinit var meters: MeterRegistry
    @Autowired lateinit var watch: CancellationWatch
    @Autowired lateinit var writer: OutboxSagaWriter
    @Autowired lateinit var orderRepository: OrderRepository

    private val registry = "mock://$REGISTRY_SCOPE"
    private val serializer = KafkaAvroSerializer().apply {
        configure(mapOf("schema.registry.url" to registry, "auto.register.schemas" to true,
            "value.subject.name.strategy" to "io.confluent.kafka.serializers.subject.TopicRecordNameStrategy"), false)
    }
    private val outboxDeserializer = KafkaAvroDeserializer().apply {
        configure(mapOf("schema.registry.url" to registry, "specific.avro.reader" to true), false)
    }

    // ------------------------------------------------------------------ helpers

    /** An order as the saga leaves it: CONFIRMED, no saga row, so no deadline touches it. */
    private fun order(status: String = "CONFIRMED", customer: UUID? = null): UUID {
        val id = UUID.randomUUID()
        jdbc.update(
            """INSERT INTO orders (id, idempotency_key, request_hash, quote_id, email, shipping_address, status, rejection_reason, total_minor, currency, created_at, updated_at, customer_id)
               VALUES (?, ?, 'h', ?, 'ada@example.com', '{"name":"Ada","line1":"Istiklal 1","city":"Istanbul","postalCode":"34430","country":"TR"}'::jsonb, ?,
                       CASE WHEN ? = 'REJECTED' THEN 'TIMEOUT' END, 100, 'TRY', now(), now(), ?)""",
            id, "cancel-" + id.toString().take(12), UUID.randomUUID(), status, status, customer,
        )
        jdbc.update("INSERT INTO order_line (order_id, line_no, sku, quantity, unit_price_minor) VALUES (?, 1, 'SHOE-42', 1, 100)", id)
        return id
    }

    private fun meta(type: String, order: UUID, aggregate: String = "shipment") = EventMetadata.newBuilder()
        .setEventId(UUID.randomUUID()).setEventType(type).setAggregateType(aggregate).setAggregateId(order.toString())
        .setOccurredAt(Instant.now().truncatedTo(ChronoUnit.MILLIS)).setSchemaVersion(1).setCorrelationId(order.toString())
        .setCausationId(null).setProducer("test").build()

    private fun now() = Instant.now().truncatedTo(ChronoUnit.MILLIS)

    private fun shipmentCreated(order: UUID, shipment: UUID) = ShipmentCreated.newBuilder().setMetadata(meta("ShipmentCreated", order))
        .setPayload(ShipmentCreatedPayload.newBuilder().setOrderId(order).setShipmentId(shipment).setCarrier("fake").setTrackingNumber("TRK-$shipment").build()).build()

    private fun shipmentDispatched(order: UUID, shipment: UUID) = ShipmentDispatched.newBuilder().setMetadata(meta("ShipmentDispatched", order))
        .setPayload(ShipmentDispatchedPayload.newBuilder().setOrderId(order).setShipmentId(shipment).setCarrier("fake").setTrackingNumber("TRK-$shipment").setDispatchedAt(now()).build()).build()

    private fun shipmentCancelled(order: UUID, shipment: UUID? = null) = ShipmentCancelled.newBuilder().setMetadata(meta("ShipmentCancelled", order))
        .setPayload(ShipmentCancelledPayload.newBuilder().setOrderId(order).setShipmentId(shipment).setCancelledAt(now()).build()).build()

    private fun paymentRefunded(order: UUID, refund: UUID = UUID.randomUUID()) = PaymentRefunded.newBuilder().setMetadata(meta("PaymentRefunded", order, "payment"))
        .setPayload(PaymentRefundedPayload.newBuilder().setOrderId(order).setPaymentId(UUID.randomUUID()).setRefundId(refund)
            .setAmount(MoneyRecord.newBuilder().setAmountMinor(100).setCurrency("TRY").build()).setRefundedAt(now()).build()).build()

    private fun stockReleased(order: UUID, reason: ReleaseReason) = StockReleased.newBuilder().setMetadata(meta("StockReleased", order, "reservation"))
        .setPayload(StockReleasedPayload.newBuilder().setOrderId(order).setReservationId(null).setReason(reason).build()).build()

    /** Sends the event to its topic (key = order id) and returns its event id. */
    private fun send(topic: String, order: UUID, record: SpecificRecord, key: String = order.toString()): UUID {
        val m = record.get(0) as EventMetadata
        KafkaProducer(mapOf<String, Any>("bootstrap.servers" to kafka.bootstrapServers), StringSerializer(), ByteArraySerializer()).use { p ->
            val r = ProducerRecord(topic, key, serializer.serialize(topic, record))
            r.headers().add("eventType", m.eventType.toByteArray()).add("id", m.eventId.toString().toByteArray())
            p.send(r).get()
        }
        return m.eventId
    }

    private fun sendShipment(order: UUID, record: SpecificRecord) = send("cf.shipment.events.v1", order, record)

    private fun awaitHandled(eventId: UUID) =
        await("inbox row of event $eventId") { jdbc.queryForObject("SELECT count(*) FROM inbox WHERE message_id = ?", Int::class.java, eventId) == 1 }

    private fun await(what: String, seconds: Long = 60, cond: () -> Boolean) {
        val deadline = System.nanoTime() + Duration.ofSeconds(seconds).toNanos()
        while (System.nanoTime() < deadline) {
            if (cond()) return
            Thread.sleep(100)
        }
        throw AssertionError("timed out waiting for $what")
    }

    private fun cancel(order: UUID, token: String? = null) = http.exchange(
        "/v1/orders/$order/cancellation", HttpMethod.POST, HttpEntity<Void>(HttpHeaders().apply { token?.let(::setBearerAuth) }), Map::class.java,
    )

    @Suppress("UNCHECKED_CAST")
    private fun read(order: UUID): Map<String, Any?> = http.getForEntity("/v1/orders/$order", Map::class.java).body as Map<String, Any?>

    @Suppress("UNCHECKED_CAST")
    private fun cancellationOf(order: UUID) = read(order)["cancellation"] as Map<String, Any?>?

    private fun outboxTypes(order: UUID): List<String> =
        jdbc.queryForList("SELECT type FROM outbox WHERE aggregate_id = ? ORDER BY occurred_at, type", String::class.java, order.toString())

    /** The order row locked by a transaction of the test, until [release]; commits when released. */
    private inner class RowLock(order: UUID) : AutoCloseable {
        private val connection = jdbc.dataSource!!.connection.apply { autoCommit = false }
        init {
            connection.createStatement().use { it.execute("SELECT id FROM orders WHERE id = '$order' FOR UPDATE") }
        }
        override fun close() { connection.commit(); connection.close() }
    }

    /** Statements waiting for an order row lock right now (the lock queue is first come, first served). */
    private fun waitingForOrderLock() = jdbc.queryForObject(
        "SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND query LIKE 'SELECT id FROM orders WHERE id%FOR UPDATE'", Int::class.java,
    )!!

    private fun awaitWaiting(n: Int) = await("$n statement(s) waiting for the order row") { waitingForOrderLock() == n }

    private fun outboxRow(order: UUID, type: String): Map<String, Any?> =
        jdbc.queryForMap("SELECT topic, aggregate_id, trace_parent, payload FROM outbox WHERE aggregate_id = ? AND type = ?", order.toString(), type)

    private fun counter(outcome: String) =
        meters.counter("commerceflow_messages_processed", "topic", "cf.inventory.events.v1", "outcome", outcome).count()

    // ------------------------------------------------------------------ tests

    @Test
    fun `accepted - shipping stops the parcel, the order is cancelled once, refund and stock return are recorded`() {
        val order = order()
        val shipment = UUID.randomUUID()
        awaitHandled(sendShipment(order, shipmentCreated(order, shipment)))

        val response = cancel(order)
        assertThat(response.statusCode).isEqualTo(HttpStatus.ACCEPTED)
        assertThat(response.headers.location.toString()).isEqualTo("/v1/orders/$order")
        assertThat(response.body!!["status"]).isEqualTo("CONFIRMED") // shipping decides first
        assertThat((response.body!!["cancellation"] as Map<*, *>)["status"]).isEqualTo("REQUESTED")
        assertThat(outboxTypes(order)).containsExactly("OrderCancellationRequested")
        val requestRow = outboxRow(order, "OrderCancellationRequested")
        assertThat(requestRow["topic"]).isEqualTo("cf.order.events.v1")
        assertThat(requestRow["aggregate_id"]).isEqualTo(order.toString()) // the Kafka key
        val requested = outboxDeserializer.deserialize("cf.order.events.v1", requestRow["payload"] as ByteArray) as OrderCancellationRequested
        assertThat(requested.payload.orderId).isEqualTo(order)
        assertThat(requested.metadata.eventType).isEqualTo("OrderCancellationRequested")
        assertThat(requested.metadata.aggregateId).isEqualTo(order.toString())
        assertThat(requested.metadata.correlationId).isEqualTo(order.toString())
        assertThat(requested.metadata.causationId).isNull() // started by a person, not by an event
        assertThat(requested.metadata.producer).isEqualTo("order-service")

        val answer = shipmentCancelled(order, shipment)
        val answerId = sendShipment(order, answer)
        awaitHandled(answerId)
        sendShipment(order, answer) // redelivered: same event id
        val resent = shipmentCancelled(order, shipment).also { sendShipment(order, it) } // new event id, same answer
        awaitHandled(resent.metadata.eventId)

        val cancelled = read(order)
        assertThat(cancelled["status"]).isEqualTo("CANCELLED")
        assertThat(cancelled["shipment"]).isNull() // nobody sees a parcel that will not come
        assertThat((cancelled["cancellation"] as Map<*, *>)["status"]).isEqualTo("ACCEPTED")
        assertThat((cancelled["cancellation"] as Map<*, *>)["refundedAt"]).isNull()

        assertThat(outboxTypes(order)).containsExactlyInAnyOrder("OrderCancellationRequested", "OrderCancelled")
        val payload = jdbc.queryForObject("SELECT payload FROM outbox WHERE aggregate_id = ? AND type = 'OrderCancelled'", ByteArray::class.java, order.toString())
        val event = outboxDeserializer.deserialize("cf.order.events.v1", payload) as OrderCancelled
        assertThat(event.payload.orderId).isEqualTo(order)
        assertThat(event.payload.reason).isEqualTo(CancellationReason.CUSTOMER_REQUEST)
        assertThat(event.payload.cancelledBy).isEqualTo(Actor.CUSTOMER)
        assertThat(event.metadata.causationId).isEqualTo(answerId.toString())
        assertThat(event.metadata.correlationId).isEqualTo(order.toString())
        assertThat(event.metadata.aggregateId).isEqualTo(order.toString())
        assertThat(outboxRow(order, "OrderCancelled")).containsEntry("topic", "cf.order.events.v1").containsEntry("aggregate_id", order.toString())

        // refund and stock return, each answered twice with a new event id: the first one stays
        val refund = UUID.randomUUID()
        awaitHandled(send("cf.payment.events.v1", order, paymentRefunded(order, refund)))
        awaitHandled(send("cf.payment.events.v1", order, paymentRefunded(order)))
        awaitHandled(send("cf.inventory.events.v1", order, stockReleased(order, ReleaseReason.ORDER_CANCELLED)))
        awaitHandled(send("cf.inventory.events.v1", order, stockReleased(order, ReleaseReason.ORDER_CANCELLED)))
        assertThat(cancellationOf(order)!!["refundedAt"]).isNotNull()
        assertThat(jdbc.queryForObject("SELECT refund_id FROM order_cancellation WHERE order_id = ?", UUID::class.java, order)).isEqualTo(refund)
        assertThat(jdbc.queryForObject("SELECT stock_released_at IS NOT NULL FROM order_cancellation WHERE order_id = ?", Boolean::class.java, order)).isTrue()

        // a repeat after CANCELLED is still 202 and writes nothing
        assertThat(cancel(order).statusCode).isEqualTo(HttpStatus.ACCEPTED)
        assertThat(outboxTypes(order)).containsExactlyInAnyOrder("OrderCancellationRequested", "OrderCancelled")
    }

    @Test
    fun `accepted without a shipment - shipping answers with no shipment id`() {
        val order = order()
        cancel(order)
        awaitHandled(sendShipment(order, shipmentCancelled(order, null)))
        assertThat(read(order)["status"]).isEqualTo("CANCELLED")
    }

    @Test
    fun `refused - the parcel left, the order stays confirmed and nothing is refunded`() {
        val order = order()
        val shipment = UUID.randomUUID()
        awaitHandled(sendShipment(order, shipmentCreated(order, shipment)))
        assertThat(cancel(order).statusCode).isEqualTo(HttpStatus.ACCEPTED)

        awaitHandled(sendShipment(order, shipmentDispatched(order, shipment)))
        val refused = read(order)
        assertThat(refused["status"]).isEqualTo("CONFIRMED")
        assertThat((refused["cancellation"] as Map<*, *>)["status"]).isEqualTo("REFUSED")
        assertThat((refused["shipment"] as Map<*, *>)["status"]).isEqualTo("DISPATCHED")
        assertThat(outboxTypes(order)).containsExactly("OrderCancellationRequested")

        val conflict = cancel(order)
        assertThat(conflict.statusCode).isEqualTo(HttpStatus.CONFLICT)
        assertThat(conflict.body!!["type"]).isEqualTo("https://commerceflow.dev/problems/order-already-dispatched")

        // a late ShipmentCancelled (it cannot happen, but must not be believed) changes nothing
        awaitHandled(sendShipment(order, shipmentCancelled(order, shipment)))
        assertThat(read(order)["status"]).isEqualTo("CONFIRMED")
        assertThat(outboxTypes(order)).containsExactly("OrderCancellationRequested")
    }

    @Test
    fun `a dispatch racing the request - either 409, or 202 and refused, never cancelled`() {
        val pool = Executors.newFixedThreadPool(2)
        try {
            repeat(12) {
                val order = order()
                val shipment = UUID.randomUUID()
                awaitHandled(sendShipment(order, shipmentCreated(order, shipment)))
                val dispatch = shipmentDispatched(order, shipment)
                val request = pool.submit<HttpStatus> { HttpStatus.valueOf(cancel(order).statusCode.value()) }
                val sent = pool.submit<UUID> { sendShipment(order, dispatch) }
                val status = request.get()
                awaitHandled(sent.get())

                val state = read(order)
                assertThat((state["shipment"] as Map<*, *>)["status"]).isEqualTo("DISPATCHED")
                assertThat(state["status"]).isEqualTo("CONFIRMED")
                assertThat(outboxTypes(order)).doesNotContain("OrderCancelled")
                when (status) {
                    HttpStatus.CONFLICT -> { // the dispatch came first: no request was recorded
                        assertThat(state["cancellation"]).isNull()
                        assertThat(outboxTypes(order)).isEmpty()
                    }
                    HttpStatus.ACCEPTED -> { // the request came first: the dispatch refused it
                        assertThat((state["cancellation"] as Map<*, *>)["status"]).isEqualTo("REFUSED")
                        assertThat(outboxTypes(order)).containsExactly("OrderCancellationRequested")
                    }
                    else -> throw AssertionError("unexpected $status")
                }
            }
        } finally {
            pool.shutdown()
        }
    }

    @Test
    fun `row held - the dispatch is first in line, so the request is answered 409`() {
        val order = order()
        val shipment = UUID.randomUUID()
        awaitHandled(sendShipment(order, shipmentCreated(order, shipment)))
        val pool = Executors.newSingleThreadExecutor()
        try {
            val dispatchId: UUID
            val request: java.util.concurrent.Future<org.springframework.http.ResponseEntity<Map<*, *>>>
            RowLock(order).use {
                dispatchId = sendShipment(order, shipmentDispatched(order, shipment))
                awaitWaiting(1)
                request = pool.submit<org.springframework.http.ResponseEntity<Map<*, *>>> { cancel(order) } // reads a CREATED shipment, then queues behind the dispatch
                awaitWaiting(2)
            }
            val response = request.get()
            assertThat(response.statusCode).isEqualTo(HttpStatus.CONFLICT) // checked again once locked
            assertThat(response.body!!["type"]).isEqualTo("https://commerceflow.dev/problems/order-already-dispatched")
            awaitHandled(dispatchId)
            assertThat(read(order)["cancellation"]).isNull()
            assertThat((read(order)["shipment"] as Map<*, *>)["status"]).isEqualTo("DISPATCHED")
            assertThat(outboxTypes(order)).isEmpty()
        } finally {
            pool.shutdown()
        }
    }

    @Test
    fun `row held - the request is first in line, so the dispatch refuses it`() {
        val order = order()
        val shipment = UUID.randomUUID()
        awaitHandled(sendShipment(order, shipmentCreated(order, shipment)))
        val pool = Executors.newSingleThreadExecutor()
        try {
            val dispatchId: UUID
            val request: java.util.concurrent.Future<org.springframework.http.ResponseEntity<Map<*, *>>>
            RowLock(order).use {
                request = pool.submit<org.springframework.http.ResponseEntity<Map<*, *>>> { cancel(order) }
                awaitWaiting(1)
                dispatchId = sendShipment(order, shipmentDispatched(order, shipment))
                awaitWaiting(2)
            }
            assertThat(request.get().statusCode).isEqualTo(HttpStatus.ACCEPTED)
            awaitHandled(dispatchId)
            assertThat(read(order)["status"]).isEqualTo("CONFIRMED")
            assertThat((read(order)["cancellation"] as Map<*, *>)["status"]).isEqualTo("REFUSED")
            assertThat((read(order)["shipment"] as Map<*, *>)["status"]).isEqualTo("DISPATCHED")
            assertThat(outboxTypes(order)).containsExactly("OrderCancellationRequested") // no OrderCancelled
        } finally {
            pool.shutdown()
        }
    }

    @Test
    fun `an order row that stays taken is a 503, nothing is written, and a retry works`() {
        val order = order()
        RowLock(order).use {
            val response = cancel(order)
            assertThat(response.statusCode).isEqualTo(HttpStatus.SERVICE_UNAVAILABLE)
            assertThat(response.body!!["type"]).isEqualTo("https://commerceflow.dev/problems/order-busy")
        }
        assertThat(outboxTypes(order)).isEmpty()
        assertThat(jdbc.queryForObject("SELECT count(*) FROM order_cancellation WHERE order_id = ?", Int::class.java, order)).isEqualTo(0)
        assertThat(cancel(order).statusCode).isEqualTo(HttpStatus.ACCEPTED)
    }

    @Test
    fun `a parcel that leaves after the refund is counted, nothing changes`() {
        val order = order()
        val shipment = UUID.randomUUID()
        cancel(order)
        awaitHandled(sendShipment(order, shipmentCancelled(order, shipment)))
        val counter = meters.counter("commerceflow_shipment_after_cancellation")
        val before = counter.count()

        awaitHandled(sendShipment(order, shipmentDispatched(order, shipment)))
        await("the parcel counted") { counter.count() == before + 1 }
        val state = read(order)
        assertThat(state["status"]).isEqualTo("CANCELLED")
        assertThat(state["shipment"]).isNull()
        assertThat((state["cancellation"] as Map<*, *>)["status"]).isEqualTo("ACCEPTED")
        assertThat(outboxTypes(order)).containsExactlyInAnyOrder("OrderCancellationRequested", "OrderCancelled") // no second event
    }

    @Test
    fun `the new events carry the trace of the transaction that wrote them`() {
        val order = order()
        val trace = "0af7651916cd43dd8448eb211c80319c"
        val span = "b7ad6b7169203331"
        val context = SpanContext.create(trace, span, TraceFlags.getSampled(), TraceState.getDefault())
        val stored = orderRepository.find(order)!!
        Span.wrap(context).makeCurrent().use {
            writer.requested(stored, com.commerceflow.ordering.application.Cause(order.toString(), null))
            writer.cancelled(stored, com.commerceflow.ordering.domain.CancelledBy.STAFF, com.commerceflow.ordering.application.Cause(order.toString(), UUID.randomUUID().toString()))
        }
        assertThat(outboxRow(order, "OrderCancellationRequested")["trace_parent"]).isEqualTo("00-$trace-$span-01")
        assertThat(outboxRow(order, "OrderCancelled")["trace_parent"]).isEqualTo("00-$trace-$span-01")
        val cancelled = outboxDeserializer.deserialize("cf.order.events.v1", outboxRow(order, "OrderCancelled")["payload"] as ByteArray) as OrderCancelled
        assertThat(cancelled.payload.reason).isEqualTo(CancellationReason.STAFF_ACTION)
        assertThat(cancelled.payload.cancelledBy).isEqualTo(Actor.STAFF)
    }

    @Test
    fun `parallel requests write one event and all answer 202`() {
        val order = order()
        val pool = Executors.newFixedThreadPool(8)
        try {
            val results = (1..8).map { pool.submit<HttpStatus> { HttpStatus.valueOf(cancel(order).statusCode.value()) } }.map { it.get() }
            assertThat(results).containsOnly(HttpStatus.ACCEPTED)
        } finally {
            pool.shutdown()
        }
        assertThat(outboxTypes(order)).containsExactly("OrderCancellationRequested")
        assertThat(jdbc.queryForObject("SELECT count(*) FROM order_cancellation WHERE order_id = ?", Int::class.java, order)).isEqualTo(1)
    }

    @Test
    fun `only a confirmed order can be cancelled`() {
        listOf("PENDING", "REJECTED").forEach { status ->
            val order = order(status)
            val response = cancel(order)
            assertThat(response.statusCode).isEqualTo(HttpStatus.CONFLICT)
            assertThat(response.body!!["type"]).isEqualTo("https://commerceflow.dev/problems/order-not-cancellable")
            assertThat(outboxTypes(order)).isEmpty()
        }
        assertThat(cancel(UUID.randomUUID()).statusCode).isEqualTo(HttpStatus.NOT_FOUND)
    }

    @Test
    fun `access - a guest order by id, a customer's order only for its owner and staff`() {
        val owner = UUID.randomUUID()
        val ownerToken = TestTokens.token("customer", subject = owner.toString())
        val other = TestTokens.token("customer")
        val staff = TestTokens.token("order-admin")

        val mine = order(customer = owner)
        assertThat(cancel(mine).statusCode).isEqualTo(HttpStatus.NOT_FOUND) // as for reading
        assertThat(cancel(mine, other).statusCode).isEqualTo(HttpStatus.NOT_FOUND)
        assertThat(outboxTypes(mine)).isEmpty()
        assertThat(cancel(mine, ownerToken).statusCode).isEqualTo(HttpStatus.ACCEPTED)

        val theirs = order(customer = owner)
        assertThat(cancel(theirs, staff).statusCode).isEqualTo(HttpStatus.ACCEPTED)
        assertThat(jdbc.queryForObject("SELECT cancelled_by FROM order_cancellation WHERE order_id = ?", String::class.java, theirs)).isEqualTo("STAFF")

        val guest = order()
        assertThat(cancel(guest).statusCode).isEqualTo(HttpStatus.ACCEPTED)
        assertThat(jdbc.queryForObject("SELECT cancelled_by FROM order_cancellation WHERE order_id = ?", String::class.java, guest)).isEqualTo("CUSTOMER")

        // another staff role is no order-admin; a signed-in customer on a guest order is a customer, like a guest
        val guarded = order(customer = owner)
        assertThat(cancel(guarded, TestTokens.token("catalog-admin")).statusCode).isEqualTo(HttpStatus.NOT_FOUND)
        assertThat(outboxTypes(guarded)).isEmpty()
        val guestOfCustomer = order()
        assertThat(cancel(guestOfCustomer, other).statusCode).isEqualTo(HttpStatus.ACCEPTED)
        assertThat(jdbc.queryForObject("SELECT cancelled_by FROM order_cancellation WHERE order_id = ?", String::class.java, guestOfCustomer)).isEqualTo("CUSTOMER")

        assertThat(cancel(order(), TestTokens.token("customer", expiresAt = Instant.now().minusSeconds(60))).statusCode).isEqualTo(HttpStatus.UNAUTHORIZED)
        assertThat(cancel(order(), TestTokens.token("customer", subject = "not-a-uuid")).statusCode).isEqualTo(HttpStatus.FORBIDDEN)
    }

    @Test
    fun `answers without an accepted cancellation are acknowledged and ignored`() {
        val order = order()
        val noRequest = listOf(
            send("cf.payment.events.v1", order, paymentRefunded(order)),
            send("cf.inventory.events.v1", order, stockReleased(order, ReleaseReason.ORDER_CANCELLED)),
            sendShipment(order, shipmentCancelled(order)),
        )
        noRequest.forEach(::awaitHandled)
        val unknown = UUID.randomUUID()
        awaitHandled(send("cf.payment.events.v1", unknown, paymentRefunded(unknown)))

        assertThat(read(order)["status"]).isEqualTo("CONFIRMED")
        assertThat(read(order)["cancellation"]).isNull()
        assertThat(outboxTypes(order)).isEmpty()
        val dead = readAll("cf.payment.events.v1.order-service.dlt").map { it.key() } + readAll("cf.shipment.events.v1.order-service.dlt").map { it.key() } +
            readAll("cf.inventory.events.v1.order-service.dlt").map { it.key() }
        assertThat(dead).doesNotContain(order.toString(), unknown.toString())
    }

    @Test
    fun `StockReleased for a cancelled order is not the saga's inconsistency, one for another reason still is`() {
        val order = order()
        jdbc.update("INSERT INTO saga (order_id, state, deadline) VALUES (?, 'CONFIRMED', NULL)", order)
        val before = counter("inconsistent")

        // the counter is raised after the transaction commits, so wait for it instead of for the inbox row
        val unexpected = meters.counter("commerceflow_messages_processed", "topic", "cf.inventory.events.v1", "outcome", "cancellation_unexpected")
        val unexpectedBefore = unexpected.count()
        send("cf.inventory.events.v1", order, stockReleased(order, ReleaseReason.ORDER_CANCELLED)) // no cancellation: answered, not a saga matter
        await("answer to the cancellation counted") { unexpected.count() == unexpectedBefore + 1 }
        assertThat(counter("inconsistent")).isEqualTo(before)

        send("cf.inventory.events.v1", order, stockReleased(order, ReleaseReason.EXPIRED))
        await("the inconsistency counted") { counter("inconsistent") == before + 1 }
        assertThat(counter("inconsistent")).isEqualTo(before + 1) // and only the other reason
    }

    @Test
    fun `an answer that does not belong to the order goes to the dead-letter topic`() {
        val order = order()
        val other = UUID.randomUUID()
        send("cf.shipment.events.v1", order, shipmentCancelled(other), key = order.toString()) // metadata says another order
        val next = order()
        awaitHandled(sendShipment(next, shipmentCancelled(next)))
        await("the mismatch in the DLT") { readAll("cf.shipment.events.v1.order-service.dlt").any { it.key() == order.toString() } }
    }

    @Test
    fun `the stuck gauge counts cancellations that stay open for more than ten minutes`() {
        watch.run()
        fun stuck() = meters.get("commerceflow_cancellations_stuck").gauge().value()
        val before = stuck()

        fun cancellation(status: String, ageMinutes: Long, done: Boolean = false) {
            val o = order()
            jdbc.update(
                """INSERT INTO order_cancellation (order_id, status, cancelled_by, requested_at, decided_at, refund_id, refunded_at, stock_released_at)
                   VALUES (?, ?, 'CUSTOMER', now() - make_interval(mins => ?), CASE WHEN ? = 'REQUESTED' THEN NULL ELSE now() - make_interval(mins => ?) END,
                           CASE WHEN ? THEN gen_random_uuid() END, CASE WHEN ? THEN now() END, CASE WHEN ? THEN now() END)""",
                o, status, ageMinutes.toInt(), status, ageMinutes.toInt(), done, done, done,
            )
        }
        cancellation("REQUESTED", 11)              // stuck: shipping does not answer
        cancellation("ACCEPTED", 11)               // stuck: no refund, no stock return
        cancellation("ACCEPTED", 11, done = true)  // finished
        cancellation("REFUSED", 11)                // finished
        cancellation("REQUESTED", 1)               // still young
        watch.run()
        assertThat(stuck()).isEqualTo(before + 2)
    }
}

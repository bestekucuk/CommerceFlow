package com.commerceflow.payments

import com.commerceflow.events.common.EventMetadata
import com.commerceflow.events.order.Actor
import com.commerceflow.events.order.CancellationReason
import com.commerceflow.events.order.OrderCancelled
import com.commerceflow.events.order.OrderCancelledPayload
import com.commerceflow.events.payment.AuthorizePayment
import com.commerceflow.events.payment.PaymentAuthorized
import com.commerceflow.events.payment.PaymentRefunded
import com.commerceflow.payments.application.OrderCancelledEvent
import com.commerceflow.payments.application.CommandMeta
import com.commerceflow.payments.application.OrderCancellations
import com.commerceflow.payments.application.Outcome
import com.commerceflow.payments.support.PaymentIntegrationTest
import io.confluent.kafka.serializers.KafkaAvroDeserializer
import io.confluent.kafka.serializers.KafkaAvroSerializer
import org.apache.kafka.clients.consumer.KafkaConsumer
import org.apache.kafka.clients.producer.KafkaProducer
import org.apache.kafka.clients.producer.ProducerRecord
import org.apache.kafka.common.TopicPartition
import org.apache.kafka.common.serialization.ByteArrayDeserializer
import org.apache.kafka.common.serialization.ByteArraySerializer
import org.apache.kafka.common.serialization.StringDeserializer
import org.apache.kafka.common.serialization.StringSerializer
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import org.springframework.beans.factory.annotation.Autowired
import org.springframework.jdbc.core.JdbcTemplate
import java.sql.Timestamp
import java.time.Duration
import java.time.Instant
import java.time.temporal.ChronoUnit
import java.util.UUID
import java.util.concurrent.Callable
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors

/**
 * CF-062 step 3: OrderCancelled over real Kafka, effects in real PostgreSQL. No test relies on a
 * sleep: every wait is on a condition (an inbox row, an outbox row, a dead-letter record) with a
 * generous upper bound, and negative claims are proven with a sentinel event for the same key
 * (same partition, so it is handled after everything sent before it).
 */
class OrderCancelledIT : PaymentIntegrationTest() {

    @Autowired
    lateinit var jdbc: JdbcTemplate

    @Autowired
    lateinit var cancellations: OrderCancellations

    private val registryUrl = "mock://$REGISTRY_SCOPE"
    private val serializer = KafkaAvroSerializer().apply {
        configure(mapOf("schema.registry.url" to registryUrl, "auto.register.schemas" to true,
            "value.subject.name.strategy" to "io.confluent.kafka.serializers.subject.TopicRecordNameStrategy"), false)
    }
    private val deserializer = KafkaAvroDeserializer().apply {
        configure(mapOf("schema.registry.url" to registryUrl, "specific.avro.reader" to true), false)
    }

    // ---- helpers

    private fun cancelled(order: UUID, id: UUID = UUID.randomUUID()) = OrderCancelled.newBuilder()
        .setMetadata(EventMetadata.newBuilder()
            .setEventId(id).setEventType("OrderCancelled").setAggregateType("order").setAggregateId(order.toString())
            .setOccurredAt(Instant.now().truncatedTo(ChronoUnit.MILLIS)).setSchemaVersion(1)
            .setCorrelationId("corr-$order").setCausationId(null).setProducer("order-service").build())
        .setPayload(OrderCancelledPayload.newBuilder().setOrderId(order)
            .setReason(CancellationReason.CUSTOMER_REQUEST).setCancelledBy(Actor.CUSTOMER).build())
        .build()

    private fun send(topic: String, key: String, eventType: String?, value: ByteArray?, id: String? = null) {
        KafkaProducer(mapOf<String, Any>("bootstrap.servers" to kafka.bootstrapServers), StringSerializer(), ByteArraySerializer()).use { p ->
            val rec = ProducerRecord(topic, key, value)
            if (eventType != null) rec.headers().add("eventType", eventType.toByteArray())
            if (id != null) rec.headers().add("id", id.toByteArray())
            p.send(rec).get()
        }
    }

    private fun sendCancelled(order: UUID, event: OrderCancelled = cancelled(order)): OrderCancelled {
        send(ORDERS, order.toString(), "OrderCancelled", serializer.serialize(ORDERS, event), event.metadata.eventId.toString())
        return event
    }

    private fun insertPayment(order: UUID, status: String = "AUTHORIZED", amount: Long = 129_900): UUID {
        val id = UUID.randomUUID()
        val declined = status == "DECLINED"
        jdbc.update(
            "INSERT INTO payment (id, order_id, amount_minor, currency, status, provider_reference, decline_reason, created_at) VALUES (?,?,?,?,?,?,?,?)",
            id, order, amount, "TRY", status, if (declined) null else "fake-auth-$id", if (declined) "DECLINED" else null,
            Timestamp.from(Instant.now()),
        )
        return id
    }

    private fun await(what: String, cond: () -> Boolean) {
        val deadline = System.nanoTime() + Duration.ofSeconds(90).toNanos()
        while (System.nanoTime() < deadline) {
            if (cond()) return
            Thread.sleep(100)
        }
        throw AssertionError("timed out waiting for $what")
    }

    private fun handled(eventId: UUID) = jdbc.queryForObject(
        "SELECT count(*) FROM inbox WHERE message_id = ? AND consumer = 'payment-service.order-cancelled'", Int::class.java, eventId) == 1

    private fun outbox(order: UUID, type: String): List<ByteArray> =
        jdbc.query("SELECT payload FROM outbox WHERE aggregate_id = ? AND type = ?", { rs, _ -> rs.getBytes("payload") }, order.toString(), type)

    private fun status(order: UUID) = jdbc.queryForObject("SELECT status FROM payment WHERE order_id = ?", String::class.java, order)

    /** All records of a topic as of now, read by assigned partitions (no consumer group, no offsets committed). */
    private fun readAll(topic: String): List<Triple<String?, String?, ByteArray?>> {
        KafkaConsumer(mapOf<String, Any>("bootstrap.servers" to kafka.bootstrapServers), StringDeserializer(), ByteArrayDeserializer()).use { c ->
            val partitions = c.partitionsFor(topic).map { TopicPartition(topic, it.partition()) }
            c.assign(partitions)
            c.seekToBeginning(partitions)
            val end = c.endOffsets(partitions)
            val out = mutableListOf<Triple<String?, String?, ByteArray?>>()
            val deadline = System.nanoTime() + Duration.ofSeconds(30).toNanos()
            while (partitions.any { c.position(it) < end.getValue(it) } && System.nanoTime() < deadline) {
                c.poll(Duration.ofMillis(500)).forEach {
                    out += Triple(it.key(), it.headers().lastHeader("eventType")?.value()?.let(::String), it.value())
                }
            }
            return out
        }
    }

    private fun dltFor(key: String, topic: String = ORDERS) = readAll("$topic.payment-service.dlt").filter { it.first == key }

    private fun awaitDlt(key: String, count: Int, topic: String = ORDERS): List<Triple<String?, String?, ByteArray?>> {
        var found = emptyList<Triple<String?, String?, ByteArray?>>()
        await("$count dead-letter record(s) for $key on $topic") { found = dltFor(key, topic); found.size >= count }
        return found
    }

    // ---- tests

    @Test
    fun `duplicates and a second event id refund once and publish PaymentRefunded once`() {
        val order = UUID.randomUUID()
        val paymentId = insertPayment(order)
        val first = cancelled(order)
        repeat(3) { sendCancelled(order, first) } // redelivery of the same event
        val again = sendCancelled(order)            // new event id, same order
        val sentinel = sendCancelled(order)         // same key, so handled after everything above
        await("the sentinel to be handled") { handled(sentinel.metadata.eventId) }

        assertThat(handled(again.metadata.eventId)).isTrue()
        assertThat(status(order)).isEqualTo("REFUNDED")
        val rows = outbox(order, "PaymentRefunded")
        assertThat(rows).hasSize(1)
        val event = deserializer.deserialize(REPLY_TOPIC, rows.single()) as PaymentRefunded
        assertThat(event.payload.paymentId).isEqualTo(paymentId)
        assertThat(event.payload.amount.amountMinor).isEqualTo(129_900)
        assertThat(event.payload.amount.currency).isEqualTo("TRY")
        assertThat(event.metadata.causationId).isEqualTo(first.metadata.eventId.toString())
        assertThat(event.metadata.correlationId).isEqualTo("corr-$order")
        assertThat(event.metadata.producer).isEqualTo("payment-service")
        assertThat(event.metadata.aggregateId).isEqualTo(order.toString())
        val stored = jdbc.queryForMap("SELECT refund_id, refund_reference FROM payment WHERE order_id = ?", order)
        assertThat(stored["refund_id"]).isEqualTo(event.payload.refundId)
        assertThat(stored["refund_reference"] as String).startsWith("fake-refund-")
        assertThat(dltFor(order.toString())).isEmpty()
    }

    @Test
    fun `parallel deliveries of different events refund once`() {
        val order = UUID.randomUUID()
        insertPayment(order)
        val outcomes = runInParallel(8) { cancellations.onOrderCancelled(event(order, UUID.randomUUID())) }
        assertThat(outcomes.count { it == Outcome.PROCESSED }).isEqualTo(1)
        assertThat(outcomes.count { it == Outcome.ALREADY_REFUNDED }).isEqualTo(7)
        assertThat(outbox(order, "PaymentRefunded")).hasSize(1)
        assertThat(status(order)).isEqualTo("REFUNDED")
    }

    @Test
    fun `parallel deliveries of the same event refund once`() {
        val order = UUID.randomUUID()
        insertPayment(order)
        val id = UUID.randomUUID()
        val outcomes = runInParallel(8) { cancellations.onOrderCancelled(event(order, id)) }
        assertThat(outcomes.count { it == Outcome.PROCESSED }).isEqualTo(1)
        assertThat(outcomes.count { it == Outcome.DUPLICATE }).isEqualTo(7)
        assertThat(outbox(order, "PaymentRefunded")).hasSize(1)
    }

    @Test
    fun `a cancel for a payment that is not authorized is dead-lettered, changes nothing and blocks nothing`() {
        val none = UUID.randomUUID()
        val voided = UUID.randomUUID().also { insertPayment(it, "VOIDED") }
        val declined = UUID.randomUUID().also { insertPayment(it, "DECLINED", 2_000_000) }
        val events = listOf(none, voided, declined).associateWith { sendCancelled(it) }

        events.forEach { (order, event) ->
            val dead = awaitDlt(order.toString(), 1)
            assertThat(dead.single().third).isEqualTo(serializer.serialize(ORDERS, event)) // original bytes
            assertThat(outbox(order, "PaymentRefunded")).isEmpty()
            assertThat(handled(event.metadata.eventId)).describedAs("inbox row rolled back with the failure").isFalse()
        }
        assertThat(status(voided)).isEqualTo("VOIDED")
        assertThat(status(declined)).isEqualTo("DECLINED")

        // the partition is not stuck: once the payment exists, a new cancel for the same key is handled
        insertPayment(none)
        val later = sendCancelled(none)
        await("the later cancel to be handled") { handled(later.metadata.eventId) }
        assertThat(status(none)).isEqualTo("REFUNDED")
        assertThat(dltFor(none.toString())).hasSize(1) // dead-lettered once, not retried
    }

    @Test
    fun `refunded payments answer late authorize and void without reviving`() {
        val order = UUID.randomUUID()
        insertPayment(order)
        val e = sendCancelled(order)
        await("the refund") { handled(e.metadata.eventId) }
        assertThat(status(order)).isEqualTo("REFUNDED")
        // the commands listener reads the same payment: a late AuthorizePayment must fail, not authorize
        val auth = AuthorizePayment.newBuilder()
            .setMetadata(EventMetadata.newBuilder().setEventId(UUID.randomUUID()).setEventType("AuthorizePayment").setAggregateType("order")
                .setAggregateId(order.toString()).setOccurredAt(Instant.now().truncatedTo(ChronoUnit.MILLIS)).setSchemaVersion(1)
                .setCorrelationId(order.toString()).setCausationId(null).setProducer("order-service").build())
            .setPayload(com.commerceflow.events.payment.AuthorizePaymentPayload.newBuilder().setOrderId(order)
                .setAmount(com.commerceflow.events.common.Money.newBuilder().setAmountMinor(129_900).setCurrency("TRY").build()).build())
            .build()
        send(COMMANDS, order.toString(), "AuthorizePayment", serializer.serialize(COMMANDS, auth), auth.metadata.eventId.toString())
        await("PaymentFailed") { outbox(order, "PaymentFailed").isNotEmpty() }
        assertThat(outbox(order, "PaymentAuthorized")).isEmpty()
        // and a late VoidPayment is answered, but releases nothing
        val void = com.commerceflow.events.payment.VoidPayment.newBuilder()
            .setMetadata(EventMetadata.newBuilder().setEventId(UUID.randomUUID()).setEventType("VoidPayment").setAggregateType("order")
                .setAggregateId(order.toString()).setOccurredAt(Instant.now().truncatedTo(ChronoUnit.MILLIS)).setSchemaVersion(1)
                .setCorrelationId(order.toString()).setCausationId(null).setProducer("order-service").build())
            .setPayload(com.commerceflow.events.payment.VoidPaymentPayload.newBuilder().setOrderId(order).setPaymentId(null).build())
            .build()
        send(COMMANDS, order.toString(), "VoidPayment", serializer.serialize(COMMANDS, void), void.metadata.eventId.toString())
        await("PaymentVoided") { outbox(order, "PaymentVoided").isNotEmpty() }
        assertThat(status(order)).isEqualTo("REFUNDED")
        assertThat(outbox(order, "PaymentRefunded")).hasSize(1)
    }

    @Test
    fun `other event types on the topic are skipped without decoding`() {
        val order = UUID.randomUUID()
        insertPayment(order)
        send(ORDERS, order.toString(), "OrderConfirmed", "not even avro".toByteArray())
        send(ORDERS, order.toString(), "OrderCancellationRequested", null)
        val e = sendCancelled(order)
        await("the cancel behind the skipped records") { handled(e.metadata.eventId) }
        assertThat(status(order)).isEqualTo("REFUNDED")
        assertThat(dltFor(order.toString())).isEmpty()
    }

    @Test
    fun `poison messages go to the dead-letter topic once and do not block the key`() {
        val order = UUID.randomUUID()
        insertPayment(order)
        val valid = serializer.serialize(ORDERS, cancelled(order))
        val badVarint = valid.copyOf(5) + ByteArray(12) { 0xFF.toByte() } // header + a number that never ends
        val poison = listOf(
            "not avro".toByteArray(),
            badVarint, // Avro's InvalidNumberEncodingException
            valid.copyOf(valid.size / 2), // truncated: EOF
            serializer.serialize(ORDERS, cancelled(UUID.randomUUID())), // key differs from aggregateId
        )
        poison.forEach { send(ORDERS, order.toString(), "OrderCancelled", it) }
        send(ORDERS, order.toString(), "OrderCancelled", null) // empty value
        send(ORDERS, order.toString(), null, valid)             // no eventType header

        val dead = awaitDlt(order.toString(), 6)
        assertThat(dead.mapNotNull { it.third }.map { it.toList() }).containsAll(poison.map { it.toList() })

        val e = sendCancelled(order)
        await("the valid cancel behind the poison") { handled(e.metadata.eventId) }
        assertThat(status(order)).isEqualTo("REFUNDED")
        assertThat(dltFor(order.toString())).hasSize(6) // each dead-lettered once
    }

    @Test
    fun `the command listener also dead-letters corrupt numbers instead of retrying forever`() {
        val order = UUID.randomUUID()
        val valid = serializer.serialize(COMMANDS, AuthorizePayment.newBuilder()
            .setMetadata(EventMetadata.newBuilder().setEventId(UUID.randomUUID()).setEventType("AuthorizePayment").setAggregateType("order")
                .setAggregateId(order.toString()).setOccurredAt(Instant.now().truncatedTo(ChronoUnit.MILLIS)).setSchemaVersion(1)
                .setCorrelationId(order.toString()).setCausationId(null).setProducer("order-service").build())
            .setPayload(com.commerceflow.events.payment.AuthorizePaymentPayload.newBuilder().setOrderId(order)
                .setAmount(com.commerceflow.events.common.Money.newBuilder().setAmountMinor(500).setCurrency("TRY").build()).build())
            .build())
        val badVarint = valid.copyOf(5) + ByteArray(12) { 0xFF.toByte() }
        send(COMMANDS, order.toString(), "AuthorizePayment", badVarint)
        awaitDlt(order.toString(), 1, COMMANDS).also { assertThat(it.single().third).isEqualTo(badVarint) }

        send(COMMANDS, order.toString(), "AuthorizePayment", valid)
        await("the authorization behind the corrupt command") { outbox(order, "PaymentAuthorized").isNotEmpty() }
        assertThat((deserializer.deserialize(REPLY_TOPIC, outbox(order, "PaymentAuthorized").single()) as PaymentAuthorized).payload.orderId).isEqualTo(order)
    }

    // ---- redelivery after a failure inside the transaction (real PostgreSQL transaction, no mocks of the database)

    /** Provider that records every key and fails the first call; wraps the real fake provider. */
    private class FlakyProvider(var failFirst: Boolean) : com.commerceflow.payments.domain.PaymentProvider {
        private val delegate = com.commerceflow.payments.infrastructure.provider.FakePaymentProvider()
        val keys = java.util.concurrent.CopyOnWriteArrayList<String>()
        override fun authorize(orderId: UUID, amount: com.commerceflow.payments.domain.Money, idempotencyKey: String) =
            delegate.authorize(orderId, amount, idempotencyKey)
        override fun void(reference: String) = delegate.void(reference)
        override fun refund(reference: String, amount: com.commerceflow.payments.domain.Money, idempotencyKey: String): com.commerceflow.payments.domain.Refund {
            keys += idempotencyKey
            if (failFirst) { failFirst = false; throw IllegalStateException("provider unavailable") }
            return delegate.refund(reference, amount, idempotencyKey)
        }
    }

    @Autowired lateinit var jdbcClient: org.springframework.jdbc.core.simple.JdbcClient
    @Autowired lateinit var txManager: org.springframework.transaction.PlatformTransactionManager
    @Autowired lateinit var avroSerializer: KafkaAvroSerializer

    /** The use case with the real adapters; the TransactionTemplate stands in for the proxy's @Transactional. */
    private fun transactional(provider: com.commerceflow.payments.domain.PaymentProvider, failPublishOnce: Boolean): (OrderCancelledEvent) -> Outcome {
        val clock = java.time.Clock.systemUTC()
        val real = com.commerceflow.payments.infrastructure.outbox.OutboxPaymentReplyPublisher(jdbcClient, avroSerializer, clock)
        var fail = failPublishOnce
        val publisher = object : com.commerceflow.payments.application.PaymentReplyPublisher {
            override fun publish(reply: com.commerceflow.payments.application.PaymentReply, cause: CommandMeta) {
                if (fail) { fail = false; throw IllegalStateException("outbox write failed after the provider refunded") }
                real.publish(reply, cause)
            }
        }
        val useCase = OrderCancellations(
            com.commerceflow.payments.infrastructure.persistence.JdbcPaymentRepository(jdbcClient), provider,
            com.commerceflow.payments.infrastructure.persistence.JdbcInbox(jdbcClient), publisher, clock,
        )
        val template = org.springframework.transaction.support.TransactionTemplate(txManager)
        return { e -> template.execute { useCase.onOrderCancelled(e) }!! }
    }

    private fun assertRefundedOnce(order: UUID, provider: FlakyProvider) {
        assertThat(provider.keys).containsExactly("refund:$order", "refund:$order")
        assertThat(status(order)).isEqualTo("REFUNDED")
        assertThat(outbox(order, "PaymentRefunded")).hasSize(1)
        assertThat(jdbc.queryForObject("SELECT count(*) FROM payment WHERE order_id = ?", Int::class.java, order)).isEqualTo(1)
    }

    @Test
    fun `a provider error rolls everything back and the redelivery refunds with the same key`() {
        val order = UUID.randomUUID()
        insertPayment(order)
        val provider = FlakyProvider(failFirst = true)
        val handle = transactional(provider, failPublishOnce = false)
        val e = event(order, UUID.randomUUID())

        org.assertj.core.api.Assertions.assertThatThrownBy { handle(e) }.isInstanceOf(IllegalStateException::class.java)
        assertThat(status(order)).isEqualTo("AUTHORIZED")
        assertThat(handled(e.meta.eventId)).describedAs("inbox row rolled back").isFalse()
        assertThat(outbox(order, "PaymentRefunded")).isEmpty()

        assertThat(handle(e)).isEqualTo(Outcome.PROCESSED) // the redelivery
        assertRefundedOnce(order, provider)
    }

    @Test
    fun `an outbox failure after the provider refunded rolls back and the redelivery refunds with the same key`() {
        val order = UUID.randomUUID()
        insertPayment(order)
        val provider = FlakyProvider(failFirst = false).also { it.keys.clear() }
        val handle = transactional(provider, failPublishOnce = true)
        val e = event(order, UUID.randomUUID())

        org.assertj.core.api.Assertions.assertThatThrownBy { handle(e) }.isInstanceOf(IllegalStateException::class.java)
        assertThat(provider.keys).containsExactly("refund:$order") // the provider did refund
        assertThat(status(order)).isEqualTo("AUTHORIZED")          // but nothing of it was committed
        assertThat(handled(e.meta.eventId)).isFalse()
        assertThat(outbox(order, "PaymentRefunded")).isEmpty()

        assertThat(handle(e)).isEqualTo(Outcome.PROCESSED)
        assertRefundedOnce(order, provider)
    }

    // ---- parallel helper

    private fun event(order: UUID, id: UUID) = OrderCancelledEvent(CommandMeta(id, "OrderCancelled", order.toString(), 1, "corr-$order"), order)

    /** Starts [n] calls at the same moment and returns their outcomes. */
    private fun runInParallel(n: Int, call: () -> Outcome): List<Outcome> {
        val pool = Executors.newFixedThreadPool(n)
        try {
            val ready = CountDownLatch(n)
            val go = CountDownLatch(1)
            val futures = (1..n).map {
                pool.submit(Callable {
                    ready.countDown()
                    go.await()
                    call()
                })
            }
            ready.await()
            go.countDown()
            return futures.map { it.get(60, java.util.concurrent.TimeUnit.SECONDS) }
        } finally {
            pool.shutdownNow()
        }
    }

    companion object {
        const val ORDERS = "cf.order.events.v1"
        const val COMMANDS = "cf.payment.commands.v1"
    }
}

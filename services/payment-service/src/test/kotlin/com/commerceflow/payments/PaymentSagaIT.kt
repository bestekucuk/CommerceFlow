package com.commerceflow.payments

import com.commerceflow.events.common.EventMetadata
import com.commerceflow.events.common.Money
import com.commerceflow.events.payment.AuthorizePayment
import com.commerceflow.events.payment.AuthorizePaymentPayload
import com.commerceflow.events.payment.PaymentAuthorized
import com.commerceflow.events.payment.PaymentFailed
import com.commerceflow.events.payment.PaymentVoided
import com.commerceflow.events.payment.VoidPayment
import com.commerceflow.events.payment.VoidPaymentPayload
import com.commerceflow.payments.support.PaymentIntegrationTest
import io.confluent.kafka.serializers.KafkaAvroDeserializer
import io.confluent.kafka.serializers.KafkaAvroSerializer
import org.apache.avro.specific.SpecificRecord
import org.apache.kafka.clients.consumer.ConsumerConfig
import org.apache.kafka.clients.consumer.KafkaConsumer
import org.apache.kafka.clients.producer.KafkaProducer
import org.apache.kafka.clients.producer.ProducerRecord
import org.apache.kafka.common.serialization.ByteArrayDeserializer
import org.apache.kafka.common.serialization.ByteArraySerializer
import org.apache.kafka.common.serialization.StringDeserializer
import org.apache.kafka.common.serialization.StringSerializer
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import org.springframework.beans.factory.annotation.Autowired
import org.springframework.jdbc.core.JdbcTemplate
import java.time.Duration
import java.time.Instant
import java.time.temporal.ChronoUnit
import java.util.UUID

/** Commands over real Kafka, effects and replies in real PostgreSQL. */
class PaymentSagaIT : PaymentIntegrationTest() {

    @Autowired
    lateinit var jdbc: JdbcTemplate

    private val registryUrl = "mock://$REGISTRY_SCOPE"

    // the test plays the order saga: it registers its command schemas as the pipeline would
    private val commandSerializer = KafkaAvroSerializer().apply {
        configure(mapOf("schema.registry.url" to registryUrl, "auto.register.schemas" to true,
            "value.subject.name.strategy" to "io.confluent.kafka.serializers.subject.TopicRecordNameStrategy"), false)
    }
    private val replyDeserializer = KafkaAvroDeserializer().apply {
        configure(mapOf("schema.registry.url" to registryUrl, "specific.avro.reader" to true), false)
    }

    private fun meta(type: String, order: UUID, id: UUID = UUID.randomUUID()) = EventMetadata.newBuilder()
        .setEventId(id).setEventType(type).setAggregateType("order").setAggregateId(order.toString())
        .setOccurredAt(Instant.now().truncatedTo(ChronoUnit.MILLIS)).setSchemaVersion(1)
        .setCorrelationId(order.toString()).setCausationId(null).setProducer("order-service").build()

    private fun authorize(order: UUID, amountMinor: Long, id: UUID = UUID.randomUUID()) = AuthorizePayment.newBuilder()
        .setMetadata(meta("AuthorizePayment", order, id))
        .setPayload(AuthorizePaymentPayload.newBuilder().setOrderId(order)
            .setAmount(Money.newBuilder().setAmountMinor(amountMinor).setCurrency("TRY").build()).build())
        .build()

    private fun void(order: UUID) = VoidPayment.newBuilder().setMetadata(meta("VoidPayment", order))
        .setPayload(VoidPaymentPayload.newBuilder().setOrderId(order).setPaymentId(null).build()).build()

    private fun send(order: UUID, eventType: String, value: ByteArray, id: String) {
        KafkaProducer(mapOf<String, Any>("bootstrap.servers" to kafka.bootstrapServers), StringSerializer(), ByteArraySerializer()).use { p ->
            val rec = ProducerRecord(COMMANDS, order.toString(), value)
            rec.headers().add("eventType", eventType.toByteArray()).add("id", id.toByteArray())
            p.send(rec).get()
        }
    }

    private fun send(record: SpecificRecord, order: UUID) {
        val meta = record.get(0) as EventMetadata
        send(order, meta.eventType, commandSerializer.serialize(COMMANDS, record), meta.eventId.toString())
    }

    private fun await(what: String, cond: () -> Boolean) {
        val deadline = System.nanoTime() + Duration.ofSeconds(45).toNanos()
        while (System.nanoTime() < deadline) {
            if (cond()) return
            Thread.sleep(200)
        }
        throw AssertionError("timed out waiting for $what")
    }

    private fun replies(order: UUID): List<Any> =
        jdbc.query("SELECT payload FROM outbox WHERE aggregate_id = ? ORDER BY occurred_at", { rs, _ ->
            replyDeserializer.deserialize(REPLY_TOPIC, rs.getBytes("payload"))
        }, order.toString())

    @Test
    fun `authorize, repeat and void over Kafka`() {
        val order = UUID.randomUUID()
        val cmdId = UUID.randomUUID()
        val cmd = authorize(order, 129_900, cmdId)
        repeat(2) { send(cmd, order) } // redelivery
        await("PaymentAuthorized") { replies(order).isNotEmpty() }
        Thread.sleep(1500)
        val authorized = replies(order).single() as PaymentAuthorized
        assertThat(authorized.payload.amount.amountMinor).isEqualTo(129_900)
        assertThat(authorized.metadata.causationId).isEqualTo(cmdId.toString())
        assertThat(authorized.metadata.correlationId).isEqualTo(order.toString())
        assertThat(authorized.metadata.producer).isEqualTo("payment-service")

        send(void(order), order)
        await("PaymentVoided") { replies(order).size == 2 }
        val voided = replies(order)[1] as PaymentVoided
        assertThat(voided.payload.paymentId).isEqualTo(authorized.payload.paymentId)
        assertThat(jdbc.queryForObject("SELECT status FROM payment WHERE order_id = ?", String::class.java, order)).isEqualTo("VOIDED")
    }

    @Test
    fun `amounts over the fake limit are declined`() {
        val order = UUID.randomUUID()
        send(authorize(order, 1_000_001), order)
        await("PaymentFailed") { replies(order).isNotEmpty() }
        val failed = replies(order).single() as PaymentFailed
        assertThat(failed.payload.reason.name).isEqualTo("DECLINED")
    }

    @Test
    fun `poison messages are dead-lettered and do not block later commands`() {
        val order = UUID.randomUUID()
        send(order, "AuthorizePayment", "not avro".toByteArray(), UUID.randomUUID().toString())
        send(authorize(order, 100), order) // same key, same partition, after the poison message
        await("reply after the poison message") { replies(order).isNotEmpty() }

        KafkaConsumer(mapOf<String, Any>(
            "bootstrap.servers" to kafka.bootstrapServers, ConsumerConfig.GROUP_ID_CONFIG to "it-dlt-${UUID.randomUUID()}",
            ConsumerConfig.AUTO_OFFSET_RESET_CONFIG to "earliest",
        ), StringDeserializer(), ByteArrayDeserializer()).use { c ->
            c.subscribe(listOf("$COMMANDS.payment-service.dlt"))
            var found = false
            val deadline = System.nanoTime() + Duration.ofSeconds(30).toNanos()
            while (!found && System.nanoTime() < deadline) {
                found = c.poll(Duration.ofSeconds(1)).any { it.key() == order.toString() && String(it.value()) == "not avro" }
            }
            assertThat(found).describedAs("poison message in the DLT with its original bytes").isTrue()
        }
    }

    companion object {
        const val COMMANDS = "cf.payment.commands.v1"
    }
}

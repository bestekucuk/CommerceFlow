package com.commerceflow.ordering.infrastructure.messaging

import com.commerceflow.events.common.EventMetadata
import com.commerceflow.events.inventory.StockReleased
import com.commerceflow.events.inventory.StockReservationFailed
import com.commerceflow.events.inventory.StockReserved
import com.commerceflow.events.payment.PaymentAuthorized
import com.commerceflow.events.payment.PaymentFailed
import com.commerceflow.events.payment.PaymentVoided
import com.commerceflow.ordering.application.ReplyOutcome
import com.commerceflow.ordering.application.SagaCoordinator
import com.commerceflow.ordering.application.SagaReply
import com.commerceflow.ordering.domain.SagaInput
import io.confluent.kafka.schemaregistry.client.rest.exceptions.RestClientException
import io.confluent.kafka.serializers.KafkaAvroDeserializer
import io.micrometer.core.instrument.MeterRegistry
import org.apache.kafka.clients.consumer.ConsumerRecord
import org.apache.kafka.common.errors.SerializationException
import org.slf4j.LoggerFactory
import org.slf4j.MDC
import org.springframework.kafka.annotation.KafkaListener
import java.util.UUID

/** A reply that can never be processed (it goes to the dead-letter topic). */
class InvalidReply(message: String) : RuntimeException(message)

/**
 * Consumes the participants' replies (cf.inventory.events.v1, cf.payment.events.v1) and
 * hands them to the saga. Offsets are committed after the listener returns (ack mode
 * RECORD), i.e. after the saga transaction; the inbox removes redeliveries. Other event
 * types on these topics are skipped.
 */
class SagaReplyListener(
    private val deserializer: KafkaAvroDeserializer,
    private val coordinator: SagaCoordinator,
    private val meters: MeterRegistry,
) {
    private val log = LoggerFactory.getLogger(javaClass)

    @KafkaListener(topics = [INVENTORY_EVENTS, PAYMENT_EVENTS], groupId = GROUP)
    fun onMessage(record: ConsumerRecord<String?, ByteArray?>) {
        val eventType = record.headers().lastHeader("eventType")?.value()?.let { String(it) }
            ?: throw InvalidReply("record without eventType header")
        if (eventType !in HANDLED) {
            count(record.topic(), "skipped")
            return
        }
        val value = record.value() ?: throw InvalidReply("empty value")
        val decoded = try {
            deserializer.deserialize(record.topic(), value)
        } catch (e: SerializationException) {
            if (registryUnavailable(e)) throw e
            throw InvalidReply("undecodable payload: ${e.message}")
        }
        val (meta, orderId, input) = when (decoded) {
            is StockReserved -> Triple(decoded.metadata, decoded.payload.orderId, SagaInput.StockReserved(decoded.payload.reservationId, decoded.payload.expiresAt))
            is StockReservationFailed -> Triple(decoded.metadata, decoded.payload.orderId, SagaInput.StockReservationFailed)
            is StockReleased -> Triple(decoded.metadata, decoded.payload.orderId, SagaInput.StockReleased)
            is PaymentAuthorized -> Triple(decoded.metadata, decoded.payload.orderId, SagaInput.PaymentAuthorized(decoded.payload.paymentId))
            is PaymentFailed -> Triple(decoded.metadata, decoded.payload.orderId, SagaInput.PaymentFailed)
            is PaymentVoided -> Triple(decoded.metadata, decoded.payload.orderId, SagaInput.PaymentVoided)
            else -> throw InvalidReply("payload ${decoded?.javaClass?.simpleName} does not match eventType $eventType")
        }
        checkEnvelope(record, meta, eventType, orderId)
        MDC.put("correlation_id", meta.correlationId)
        try {
            val outcome = coordinator.onReply(SagaReply(meta.eventId, orderId, input, meta.correlationId))
            count(record.topic(), outcome.name.lowercase())
            if (outcome == ReplyOutcome.INCONSISTENT) {
                log.warn("stock of a CONFIRMED order was released: check the order type={} order={}", eventType, orderId)
            } else {
                log.info("saga reply handled type={} order={} outcome={}", eventType, orderId, outcome)
            }
        } finally {
            MDC.remove("correlation_id")
        }
    }

    private fun checkEnvelope(record: ConsumerRecord<String?, ByteArray?>, meta: EventMetadata, eventType: String, orderId: UUID) {
        val headerId = record.headers().lastHeader("id")?.value()?.let { String(it) }
        when {
            meta.eventType != eventType -> throw InvalidReply("header eventType $eventType differs from metadata ${meta.eventType}")
            meta.schemaVersion != 1 -> throw InvalidReply("unsupported schema version ${meta.schemaVersion}")
            headerId != null && headerId != meta.eventId.toString() -> throw InvalidReply("header id differs from metadata.eventId")
            record.key() != orderId.toString() || meta.aggregateId != orderId.toString() ->
                throw InvalidReply("key ${record.key()} / aggregateId ${meta.aggregateId} differ from orderId $orderId")
        }
    }

    private fun count(topic: String, outcome: String) =
        meters.counter("commerceflow_messages_processed", "topic", topic, "outcome", outcome).increment()

    companion object {
        const val INVENTORY_EVENTS = "cf.inventory.events.v1"
        const val PAYMENT_EVENTS = "cf.payment.events.v1"
        const val GROUP = "order-service"
        val HANDLED = setOf("StockReserved", "StockReservationFailed", "StockReleased", "PaymentAuthorized", "PaymentFailed", "PaymentVoided")

        fun dltFor(topic: String) = "$topic.order-service.dlt"

        /** Registry unreachable or failing: retry. Unknown id or corrupt bytes: DLT. */
        fun registryUnavailable(e: Throwable): Boolean = generateSequence(e) { it.cause }.any {
            (it is java.io.IOException && it !is java.io.EOFException) ||
                (it is RestClientException && (it.status >= 500 || it.status == 408 || it.status == 429))
        }
    }
}

package com.commerceflow.ordering.infrastructure.messaging

import com.commerceflow.events.shipment.ShipmentCreated
import com.commerceflow.events.shipment.ShipmentDelivered
import com.commerceflow.events.shipment.ShipmentDispatched
import com.commerceflow.ordering.application.ShipmentOutcome
import com.commerceflow.ordering.application.ShipmentReply
import com.commerceflow.ordering.application.ShipmentTracker
import com.commerceflow.ordering.domain.Shipment
import com.commerceflow.ordering.domain.ShipmentStatus
import io.confluent.kafka.serializers.KafkaAvroDeserializer
import io.micrometer.core.instrument.MeterRegistry
import org.apache.kafka.clients.consumer.ConsumerRecord
import org.slf4j.LoggerFactory
import org.slf4j.MDC
import org.springframework.kafka.annotation.KafkaListener

/**
 * Consumes ShipmentCreated, ShipmentDispatched and ShipmentDelivered (cf.shipment.events.v1) and
 * records them on the order. Same rules as the saga replies: offset committed after the
 * transaction, inbox removes redeliveries, permanent errors go to `<topic>.order-service.dlt`.
 */
class ShipmentListener(
    deserializer: KafkaAvroDeserializer,
    private val tracker: ShipmentTracker,
    private val meters: MeterRegistry,
) {
    private val log = LoggerFactory.getLogger(javaClass)
    private val decoding = ReplyDecoding(deserializer)

    @KafkaListener(topics = [SHIPMENT_EVENTS], groupId = SagaReplyListener.GROUP)
    fun onMessage(record: ConsumerRecord<String?, ByteArray?>) {
        val eventType = ReplyDecoding.eventType(record)
        if (eventType !in HANDLED) {
            count(record.topic(), "skipped")
            return
        }
        val decoded = decoding.decode(record, eventType)
        val (meta, orderId, shipment) = when (decoded) {
            is ShipmentCreated -> Triple(decoded.metadata, decoded.payload.orderId,
                Shipment(decoded.payload.shipmentId, ShipmentStatus.CREATED, decoded.payload.carrier, decoded.payload.trackingNumber))
            is ShipmentDispatched -> Triple(decoded.metadata, decoded.payload.orderId,
                Shipment(decoded.payload.shipmentId, ShipmentStatus.DISPATCHED, decoded.payload.carrier, decoded.payload.trackingNumber))
            is ShipmentDelivered -> Triple(decoded.metadata, decoded.payload.orderId,
                Shipment(decoded.payload.shipmentId, ShipmentStatus.DELIVERED, null, null))
            else -> throw InvalidReply("payload ${decoded?.javaClass?.simpleName} does not match eventType $eventType")
        }
        ReplyDecoding.checkEnvelope(record, meta, eventType, orderId)
        MDC.put("correlation_id", meta.correlationId)
        try {
            val outcome = tracker.onShipment(ShipmentReply(meta.eventId, orderId, shipment))
            count(record.topic(), outcome.name.lowercase())
            when (outcome) {
                ShipmentOutcome.UNKNOWN_ORDER, ShipmentOutcome.NOT_CONFIRMED, ShipmentOutcome.OTHER_SHIPMENT ->
                    log.warn("shipment event ignored type={} order={} reason={}", eventType, orderId, outcome)
                else -> log.info("shipment event handled type={} order={} outcome={}", eventType, orderId, outcome)
            }
        } finally {
            MDC.remove("correlation_id")
        }
    }

    private fun count(topic: String, outcome: String) =
        meters.counter("commerceflow_messages_processed", "topic", topic, "outcome", outcome).increment()

    companion object {
        const val SHIPMENT_EVENTS = "cf.shipment.events.v1"
        val HANDLED = setOf("ShipmentCreated", "ShipmentDispatched", "ShipmentDelivered")
    }
}

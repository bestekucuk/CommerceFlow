package com.commerceflow.payments.infrastructure.messaging

import com.commerceflow.events.order.OrderCancelled
import com.commerceflow.payments.application.InvalidCommand
import com.commerceflow.payments.application.OrderCancelledEvent
import com.commerceflow.payments.application.OrderCancellations
import io.micrometer.core.instrument.MeterRegistry
import org.apache.kafka.clients.consumer.ConsumerRecord
import org.slf4j.LoggerFactory
import org.slf4j.MDC
import org.springframework.kafka.annotation.KafkaListener

/**
 * Consumes cf.order.events.v1 for one event type, OrderCancelled (CF-062); every other type on
 * the topic is skipped without decoding. The offset is committed after the listener returns (ack
 * mode RECORD), i.e. after the use case's transaction committed; the inbox removes redeliveries.
 * Errors as in [PaymentCommandListener]: [InvalidCommand] (corrupt, contradicting) -> DLT
 * cf.order.events.v1.payment-service.dlt, anything else is retried with backoff.
 */
class OrderEventListener(
    private val decoding: MessageDecoding,
    private val cancellations: OrderCancellations,
    private val meters: MeterRegistry,
) {
    private val log = LoggerFactory.getLogger(javaClass)

    @KafkaListener(topics = [TOPIC], groupId = GROUP)
    fun onMessage(record: ConsumerRecord<String?, ByteArray?>) {
        val eventType = MessageDecoding.eventType(record)
        val outcome = when (eventType) {
            "OrderCancelled" -> {
                val event = decoding.decode(record, OrderCancelled::class.java)
                val meta = decoding.meta(event.metadata, record)
                MDC.put("correlation_id", meta.correlationId)
                try {
                    cancellations.onOrderCancelled(OrderCancelledEvent(meta, event.payload.orderId))
                } finally {
                    MDC.remove("correlation_id")
                }
            }
            null -> throw InvalidCommand("record without eventType header (outbox/connector misconfiguration?)")
            else -> "skipped"
        }
        meters.counter("commerceflow_messages_processed", "topic", record.topic(), "outcome", outcome.toString().lowercase()).increment()
        if (outcome != "skipped") log.info("order event handled type={} key={} outcome={}", eventType, record.key(), outcome)
    }

    companion object {
        const val TOPIC = "cf.order.events.v1"
        const val GROUP = PaymentCommandListener.GROUP
    }
}

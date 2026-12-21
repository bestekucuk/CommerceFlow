package com.commerceflow.payments.infrastructure.messaging

import com.commerceflow.events.payment.AuthorizePayment
import com.commerceflow.events.payment.VoidPayment
import com.commerceflow.payments.application.AuthorizePaymentCommand
import com.commerceflow.payments.application.CommandMeta
import com.commerceflow.payments.application.InvalidCommand
import com.commerceflow.payments.application.PaymentCommands
import com.commerceflow.payments.application.VoidPaymentCommand
import io.micrometer.core.instrument.MeterRegistry
import org.apache.kafka.clients.consumer.ConsumerRecord
import org.slf4j.LoggerFactory
import org.slf4j.MDC
import org.springframework.kafka.annotation.KafkaListener

/**
 * Consumes the saga commands on cf.payment.commands.v1. The offset is committed after the
 * listener returns (ack mode RECORD), i.e. after the use case's transaction committed;
 * the inbox removes redeliveries. Errors: [InvalidCommand] -> DLT, anything else is retried
 * with backoff ([KafkaConfig]).
 */
class PaymentCommandListener(
    private val decoding: MessageDecoding,
    private val commands: PaymentCommands,
    private val meters: MeterRegistry,
) {
    private val log = LoggerFactory.getLogger(javaClass)

    @KafkaListener(topics = [TOPIC], groupId = GROUP)
    fun onMessage(record: ConsumerRecord<String?, ByteArray?>) {
        val eventType = MessageDecoding.eventType(record)
        val outcome = when (eventType) {
            "AuthorizePayment" -> {
                val cmd = decoding.decode(record, AuthorizePayment::class.java)
                val meta = decoding.meta(cmd.metadata, record)
                withCorrelation(meta) {
                    commands.authorize(
                        AuthorizePaymentCommand(meta, cmd.payload.orderId, cmd.payload.amount.amountMinor, cmd.payload.amount.currency),
                    )
                }
            }
            "VoidPayment" -> {
                val cmd = decoding.decode(record, VoidPayment::class.java)
                val meta = decoding.meta(cmd.metadata, record)
                withCorrelation(meta) { commands.void(VoidPaymentCommand(meta, cmd.payload.orderId, cmd.payload.paymentId)) }
            }
            null -> throw InvalidCommand("record without eventType header (outbox/connector misconfiguration?)")
            else -> "skipped"
        }
        meters.counter("commerceflow_messages_processed", "topic", record.topic(), "outcome", outcome.toString().lowercase()).increment()
        log.info("command handled type={} key={} outcome={}", eventType, record.key(), outcome)
    }

    private fun <T> withCorrelation(meta: CommandMeta, block: () -> T): T {
        MDC.put("correlation_id", meta.correlationId)
        try {
            return block()
        } finally {
            MDC.remove("correlation_id")
        }
    }

    companion object {
        const val TOPIC = "cf.payment.commands.v1"
        const val GROUP = "payment-service"
        fun dltFor(topic: String) = "$topic.payment-service.dlt"
    }
}

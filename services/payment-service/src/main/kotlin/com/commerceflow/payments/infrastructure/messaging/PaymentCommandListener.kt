package com.commerceflow.payments.infrastructure.messaging

import com.commerceflow.events.common.EventMetadata
import com.commerceflow.events.payment.AuthorizePayment
import com.commerceflow.events.payment.VoidPayment
import com.commerceflow.payments.application.AuthorizePaymentCommand
import com.commerceflow.payments.application.CommandMeta
import com.commerceflow.payments.application.InvalidCommand
import com.commerceflow.payments.application.PaymentCommands
import com.commerceflow.payments.application.VoidPaymentCommand
import io.confluent.kafka.serializers.KafkaAvroDeserializer
import io.micrometer.core.instrument.MeterRegistry
import org.apache.kafka.clients.consumer.ConsumerRecord
import org.apache.kafka.common.errors.SerializationException
import org.slf4j.LoggerFactory
import org.slf4j.MDC
import org.springframework.kafka.annotation.KafkaListener
import io.confluent.kafka.schemaregistry.client.rest.exceptions.RestClientException

/**
 * Consumes the saga commands on cf.payment.commands.v1. The offset is committed after the
 * listener returns (ack mode RECORD), i.e. after the use case's transaction committed;
 * the inbox removes redeliveries. Errors: [InvalidCommand] -> DLT, anything else is retried
 * with backoff ([KafkaConfig]).
 */
class PaymentCommandListener(
    private val deserializer: KafkaAvroDeserializer,
    private val commands: PaymentCommands,
    private val meters: MeterRegistry,
) {
    private val log = LoggerFactory.getLogger(javaClass)

    @KafkaListener(topics = [TOPIC], groupId = GROUP)
    fun onMessage(record: ConsumerRecord<String?, ByteArray?>) {
        val eventType = record.headers().lastHeader("eventType")?.value()?.let { String(it) }
        val outcome = when (eventType) {
            "AuthorizePayment" -> {
                val cmd = decode(record, AuthorizePayment::class.java)
                val meta = meta(cmd.metadata, record)
                withCorrelation(meta) {
                    commands.authorize(
                        AuthorizePaymentCommand(meta, cmd.payload.orderId, cmd.payload.amount.amountMinor, cmd.payload.amount.currency),
                    )
                }
            }
            "VoidPayment" -> {
                val cmd = decode(record, VoidPayment::class.java)
                val meta = meta(cmd.metadata, record)
                withCorrelation(meta) { commands.void(VoidPaymentCommand(meta, cmd.payload.orderId, cmd.payload.paymentId)) }
            }
            null -> throw InvalidCommand("record without eventType header (outbox/connector misconfiguration?)")
            else -> "skipped"
        }
        meters.counter("commerceflow_messages_processed", "topic", record.topic(), "outcome", outcome.toString().lowercase()).increment()
        log.info("command handled type={} key={} outcome={}", eventType, record.key(), outcome)
    }

    private fun <T> decode(record: ConsumerRecord<String?, ByteArray?>, type: Class<T>): T {
        val value = record.value() ?: throw InvalidCommand("empty value")
        val decoded = try {
            deserializer.deserialize(record.topic(), value)
        } catch (e: SerializationException) {
            // registry unreachable or failing: retry. Unknown schema id, not Avro, corrupt
            // bytes: can never succeed -> DLT.
            if (registryUnavailable(e)) throw e
            throw InvalidCommand("undecodable payload: ${e.message}")
        }
        if (!type.isInstance(decoded)) throw InvalidCommand("payload is ${decoded?.javaClass?.simpleName}, expected ${type.simpleName}")
        return type.cast(decoded)
    }

    private fun meta(m: EventMetadata, record: ConsumerRecord<String?, ByteArray?>): CommandMeta {
        val headerId = record.headers().lastHeader("id")?.value()?.let { String(it) }
        if (headerId != null && headerId != m.eventId.toString()) throw InvalidCommand("header id $headerId differs from metadata.eventId ${m.eventId}")
        if (record.key() != m.aggregateId) throw InvalidCommand("key ${record.key()} differs from aggregateId ${m.aggregateId}")
        return CommandMeta(m.eventId, m.eventType, m.aggregateId, m.schemaVersion, m.correlationId)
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

        /**
         * True for failures to reach or use Schema Registry (retry); false for payloads that can
         * never decode (unknown magic byte, unknown schema id, corrupt Avro -> DLT). Confluent
         * already maps 408/503/504 and timeouts to retriable Kafka exceptions; other I/O
         * problems arrive wrapped in SerializationException.
         */
        fun registryUnavailable(e: Throwable): Boolean = generateSequence(e) { it.cause }.any {
            (it is java.io.IOException && it !is java.io.EOFException) ||
                (it is RestClientException && (it.status >= 500 || it.status == 408 || it.status == 429))
        }
    }
}

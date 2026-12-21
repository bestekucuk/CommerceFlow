package com.commerceflow.payments.infrastructure.messaging

import com.commerceflow.events.common.EventMetadata
import com.commerceflow.payments.application.CommandMeta
import com.commerceflow.payments.application.InvalidCommand
import io.confluent.kafka.schemaregistry.client.rest.exceptions.RestClientException
import io.confluent.kafka.serializers.KafkaAvroDeserializer
import org.apache.avro.InvalidNumberEncodingException
import org.apache.kafka.clients.consumer.ConsumerRecord
import org.apache.kafka.common.errors.SerializationException

/** Decoding and envelope checks shared by the listeners of commands and order events. */
class MessageDecoding(private val deserializer: KafkaAvroDeserializer) {

    /** The decoded [type]. A registry that is unreachable is rethrown (retry); anything else undecodable is [InvalidCommand] (DLT). */
    fun <T> decode(record: ConsumerRecord<String?, ByteArray?>, type: Class<T>): T {
        val value = record.value() ?: throw InvalidCommand("empty value")
        val decoded = try {
            deserializer.deserialize(record.topic(), value)
        } catch (e: SerializationException) {
            if (registryUnavailable(e)) throw e
            throw InvalidCommand("undecodable payload: ${e.message}")
        }
        if (!type.isInstance(decoded)) throw InvalidCommand("payload is ${decoded?.javaClass?.simpleName}, expected ${type.simpleName}")
        return type.cast(decoded)
    }

    fun meta(m: EventMetadata, record: ConsumerRecord<String?, ByteArray?>): CommandMeta {
        val headerId = record.headers().lastHeader("id")?.value()?.let { String(it) }
        if (headerId != null && headerId != m.eventId.toString()) throw InvalidCommand("header id $headerId differs from metadata.eventId ${m.eventId}")
        if (record.key() != m.aggregateId) throw InvalidCommand("key ${record.key()} differs from aggregateId ${m.aggregateId}")
        return CommandMeta(m.eventId, m.eventType, m.aggregateId, m.schemaVersion, m.correlationId)
    }

    companion object {
        fun eventType(record: ConsumerRecord<String?, ByteArray?>): String? =
            record.headers().lastHeader("eventType")?.value()?.let { String(it) }

        /**
         * True for failures to reach or use Schema Registry (retry); false for payloads that can
         * never decode (unknown magic byte, unknown schema id, corrupt Avro -> DLT). Avro's decoder
         * reports corrupt bytes as IOException subclasses (EOFException, InvalidNumberEncodingException);
         * those are not outages. Confluent already maps 408/503/504 and timeouts to retriable Kafka
         * exceptions; other I/O problems arrive wrapped in SerializationException.
         */
        fun registryUnavailable(e: Throwable): Boolean = generateSequence(e) { it.cause }.any {
            (it is java.io.IOException && it !is java.io.EOFException && it !is InvalidNumberEncodingException) ||
                (it is RestClientException && (it.status >= 500 || it.status == 408 || it.status == 429))
        }
    }
}

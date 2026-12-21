package com.commerceflow.ordering.infrastructure.messaging

import com.commerceflow.events.common.EventMetadata
import io.confluent.kafka.schemaregistry.client.rest.exceptions.RestClientException
import io.confluent.kafka.serializers.KafkaAvroDeserializer
import org.apache.avro.InvalidNumberEncodingException
import org.apache.kafka.clients.consumer.ConsumerRecord
import org.apache.kafka.common.errors.SerializationException
import java.util.UUID

/** A reply that can never be processed (it goes to the dead-letter topic). */
class InvalidReply(message: String) : RuntimeException(message)

/** Decoding and envelope checks shared by the listeners of replies and shipment events. */
class ReplyDecoding(private val deserializer: KafkaAvroDeserializer) {

    /** The decoded payload. A registry that is unreachable is rethrown (retry); anything else undecodable is [InvalidReply]. */
    fun decode(record: ConsumerRecord<String?, ByteArray?>, eventType: String): Any {
        val value = record.value() ?: throw InvalidReply("empty value")
        try {
            return deserializer.deserialize(record.topic(), value) ?: throw InvalidReply("payload does not match eventType $eventType")
        } catch (e: SerializationException) {
            if (registryUnavailable(e)) throw e
            throw InvalidReply("undecodable payload: ${e.message}")
        }
    }

    companion object {
        fun eventType(record: ConsumerRecord<String?, ByteArray?>): String =
            record.headers().lastHeader("eventType")?.value()?.let { String(it) } ?: throw InvalidReply("record without eventType header")

        fun checkEnvelope(record: ConsumerRecord<String?, ByteArray?>, meta: EventMetadata, eventType: String, orderId: UUID) {
            val headerId = record.headers().lastHeader("id")?.value()?.let { String(it) }
            when {
                meta.eventType != eventType -> throw InvalidReply("header eventType $eventType differs from metadata ${meta.eventType}")
                meta.schemaVersion != 1 -> throw InvalidReply("unsupported schema version ${meta.schemaVersion}")
                headerId != null && headerId != meta.eventId.toString() -> throw InvalidReply("header id differs from metadata.eventId")
                record.key() != orderId.toString() || meta.aggregateId != orderId.toString() ->
                    throw InvalidReply("key ${record.key()} / aggregateId ${meta.aggregateId} differ from orderId $orderId")
            }
        }

        /**
         * Registry unreachable or failing: retry. Unknown id or corrupt bytes: DLT. Avro's decoder
         * signals corrupt bytes with IOException subclasses (EOF, invalid number encoding), which are not outages.
         */
        fun registryUnavailable(e: Throwable): Boolean = generateSequence(e) { it.cause }.any {
            (it is java.io.IOException && it !is java.io.EOFException && it !is InvalidNumberEncodingException) ||
                (it is RestClientException && (it.status >= 500 || it.status == 408 || it.status == 429))
        }
    }
}

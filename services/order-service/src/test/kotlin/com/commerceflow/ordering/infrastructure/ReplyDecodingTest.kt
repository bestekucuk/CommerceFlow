package com.commerceflow.ordering.infrastructure

import com.commerceflow.events.common.EventMetadata
import com.commerceflow.ordering.infrastructure.messaging.InvalidReply
import com.commerceflow.ordering.infrastructure.messaging.ReplyDecoding
import io.confluent.kafka.schemaregistry.client.rest.exceptions.RestClientException
import org.apache.avro.InvalidNumberEncodingException
import org.apache.avro.io.DecoderFactory
import org.apache.kafka.clients.consumer.ConsumerRecord
import org.apache.kafka.common.errors.SerializationException
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test
import java.io.EOFException
import java.io.IOException
import java.time.Instant
import java.util.UUID

class ReplyDecodingTest {
    private val order = UUID.randomUUID()
    private val eventId = UUID.randomUUID()

    private fun meta(type: String = "ShipmentCreated", aggregateId: String = order.toString(), version: Int = 1) = EventMetadata.newBuilder()
        .setEventId(eventId).setEventType(type).setAggregateType("shipment").setAggregateId(aggregateId)
        .setOccurredAt(Instant.now()).setSchemaVersion(version).setCorrelationId("c").setCausationId(null).setProducer("test").build()

    private fun record(key: String? = order.toString(), headerId: String? = eventId.toString()) =
        ConsumerRecord<String?, ByteArray?>("t", 0, 0L, key, ByteArray(0)).also { r ->
            headerId?.let { r.headers().add("id", it.toByteArray()) }
        }

    private fun check(record: ConsumerRecord<String?, ByteArray?>, meta: EventMetadata, type: String = "ShipmentCreated") =
        ReplyDecoding.checkEnvelope(record, meta, type, order)

    @Test
    fun `a matching envelope passes, also without an id header`() {
        check(record(), meta())
        check(record(headerId = null), meta())
    }

    @Test
    fun `every envelope mismatch is an InvalidReply`() {
        assertThatThrownBy { check(record(key = UUID.randomUUID().toString()), meta()) }.isInstanceOf(InvalidReply::class.java)
        assertThatThrownBy { check(record(key = null), meta()) }.isInstanceOf(InvalidReply::class.java)
        assertThatThrownBy { check(record(), meta(aggregateId = UUID.randomUUID().toString())) }.isInstanceOf(InvalidReply::class.java)
        assertThatThrownBy { check(record(headerId = UUID.randomUUID().toString()), meta()) }.isInstanceOf(InvalidReply::class.java)
        assertThatThrownBy { check(record(), meta(version = 2)) }.isInstanceOf(InvalidReply::class.java)
        assertThatThrownBy { check(record(), meta(type = "ShipmentDelivered")) }.isInstanceOf(InvalidReply::class.java)
    }

    private fun wrapped(cause: Throwable) = SerializationException("Error retrieving Avro schema", cause)

    @Test
    fun `registry outage is retried, unknown schema is not`() {
        assertThat(ReplyDecoding.registryUnavailable(wrapped(RestClientException("not found", 404, 40403)))).isFalse()
        assertThat(ReplyDecoding.registryUnavailable(wrapped(RestClientException("down", 503, 50301)))).isTrue()
        assertThat(ReplyDecoding.registryUnavailable(wrapped(RestClientException("slow", 408, 40801)))).isTrue()
        assertThat(ReplyDecoding.registryUnavailable(wrapped(RestClientException("limited", 429, 42901)))).isTrue()
        assertThat(ReplyDecoding.registryUnavailable(wrapped(IOException("connection refused")))).isTrue()
    }

    @Test
    fun `corrupt bytes are not an outage even though Avro signals them as IOException`() {
        // a varint that never ends: this is what Avro's decoder throws for a corrupt payload
        val corrupt = ByteArray(12) { 0xFF.toByte() }
        val thrown = runCatching { DecoderFactory.get().binaryDecoder(corrupt, null).readInt() }.exceptionOrNull()
        assertThat(thrown).isInstanceOf(InvalidNumberEncodingException::class.java).isInstanceOf(IOException::class.java)

        assertThat(ReplyDecoding.registryUnavailable(wrapped(thrown!!))).isFalse()
        assertThat(ReplyDecoding.registryUnavailable(wrapped(EOFException()))).isFalse()
    }
}

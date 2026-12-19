package com.commerceflow.customer.infrastructure.outbox

import com.commerceflow.customer.application.CustomerEvent
import com.commerceflow.customer.application.CustomerEventPublisher
import com.commerceflow.events.common.EventMetadata
import com.commerceflow.events.customer.CustomerContactChanged
import com.commerceflow.events.customer.CustomerContactChangedPayload
import com.commerceflow.events.customer.CustomerRegistered
import com.commerceflow.events.customer.CustomerRegisteredPayload
import io.confluent.kafka.serializers.KafkaAvroSerializer
import io.opentelemetry.api.trace.Span
import org.apache.avro.specific.SpecificRecord
import org.springframework.jdbc.core.simple.JdbcClient
import java.sql.Timestamp
import java.time.Clock
import java.time.Instant
import java.time.temporal.ChronoUnit
import java.util.UUID

/**
 * Writes customer events to the transactional outbox (docs/event-catalog/outbox-design.md) in
 * the use case's transaction; Debezium relays the rows to Kafka. The e-mail is the only personal
 * data in an event.
 */
class OutboxCustomerEventPublisher(
    private val jdbc: JdbcClient,
    private val serializer: KafkaAvroSerializer,
    private val clock: Clock = Clock.systemUTC(),
) : CustomerEventPublisher {

    override fun publish(event: CustomerEvent, correlationId: String) {
        val id = UUID.randomUUID()
        val now = clock.instant().truncatedTo(ChronoUnit.MILLIS)
        val record: SpecificRecord = when (event) {
            is CustomerEvent.Registered -> CustomerRegistered(
                metadata("CustomerRegistered", event, id, now, correlationId), CustomerRegisteredPayload(event.customerId, event.email),
            )
            is CustomerEvent.ContactChanged -> CustomerContactChanged(
                metadata("CustomerContactChanged", event, id, now, correlationId), CustomerContactChangedPayload(event.customerId, event.email),
            )
        }
        jdbc.sql(
            """
            INSERT INTO outbox (id, aggregate_type, aggregate_id, type, topic, payload, occurred_at, trace_parent)
            VALUES (:id, 'customer', :customerId, :type, :topic, :payload, :occurredAt, :traceParent)
            """,
        )
            .param("id", id).param("customerId", event.customerId.toString()).param("type", record.schema.name).param("topic", TOPIC)
            .param("payload", serializer.serialize(TOPIC, record)).param("occurredAt", Timestamp.from(now))
            .param("traceParent", traceParent()).update()
    }

    private fun metadata(type: String, event: CustomerEvent, id: UUID, now: Instant, correlationId: String): EventMetadata =
        EventMetadata.newBuilder().setEventId(id).setEventType(type).setAggregateType("customer").setAggregateId(event.customerId.toString())
            .setOccurredAt(now).setSchemaVersion(1).setCorrelationId(correlationId).setCausationId(null).setProducer("customer-service").build()

    /** W3C traceparent of the current span, or null without a trace. */
    private fun traceParent(): String? = Span.current().spanContext.takeIf { it.isValid }?.let { "00-${it.traceId}-${it.spanId}-${it.traceFlags.asHex()}" }

    companion object {
        const val TOPIC = "cf.customer.events.v1"
    }
}

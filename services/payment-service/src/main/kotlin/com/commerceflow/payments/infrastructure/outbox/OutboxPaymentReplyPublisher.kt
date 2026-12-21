package com.commerceflow.payments.infrastructure.outbox

import com.commerceflow.events.common.EventMetadata
import com.commerceflow.events.payment.PaymentAuthorized
import com.commerceflow.events.payment.PaymentAuthorizedPayload
import com.commerceflow.events.payment.PaymentFailed
import com.commerceflow.events.payment.PaymentFailedPayload
import com.commerceflow.events.payment.PaymentFailureReason
import com.commerceflow.events.payment.PaymentRefunded
import com.commerceflow.events.payment.PaymentRefundedPayload
import com.commerceflow.events.payment.PaymentVoided
import com.commerceflow.events.payment.PaymentVoidedPayload
import com.commerceflow.payments.application.CommandMeta
import com.commerceflow.payments.application.PaymentReply
import com.commerceflow.payments.application.PaymentReplyPublisher
import io.confluent.kafka.serializers.KafkaAvroSerializer
import io.opentelemetry.api.trace.Span
import org.apache.avro.specific.SpecificRecord
import org.springframework.jdbc.core.simple.JdbcClient
import java.sql.Timestamp
import java.time.Clock
import java.time.Instant
import java.time.temporal.ChronoUnit
import java.util.UUID
import com.commerceflow.events.common.Money as MoneyRecord

/**
 * Writes saga replies to the transactional outbox in the caller's transaction
 * (docs/event-catalog/outbox-design.md); Debezium relays them to cf.payment.events.v1.
 */
class OutboxPaymentReplyPublisher(
    private val jdbc: JdbcClient,
    private val serializer: KafkaAvroSerializer,
    private val clock: Clock,
    private val ids: () -> UUID = UUID::randomUUID,
) : PaymentReplyPublisher {

    override fun publish(reply: PaymentReply, cause: CommandMeta) {
        val eventId = ids()
        val now = Instant.now(clock).truncatedTo(ChronoUnit.MILLIS)
        val record: SpecificRecord = toContract(reply, metadata(eventId, typeOf(reply), reply.orderId, now, cause))
        jdbc.sql(
            """
            INSERT INTO outbox (id, aggregate_type, aggregate_id, type, topic, payload, occurred_at, trace_parent)
            VALUES (:id, :aggregateType, :aggregateId, :type, :topic, :payload, :occurredAt, :traceParent)
            """.trimIndent(),
        )
            .param("id", eventId)
            .param("aggregateType", AGGREGATE_TYPE)
            .param("aggregateId", reply.orderId.toString())
            .param("type", typeOf(reply))
            .param("topic", TOPIC)
            .param("payload", serializer.serialize(TOPIC, record))
            .param("occurredAt", Timestamp.from(now))
            .param("traceParent", currentTraceParent())
            .update()
    }

    private fun typeOf(reply: PaymentReply) = when (reply) {
        is PaymentReply.Authorized -> "PaymentAuthorized"
        is PaymentReply.Failed -> "PaymentFailed"
        is PaymentReply.Voided -> "PaymentVoided"
        is PaymentReply.Refunded -> "PaymentRefunded"
    }

    private fun metadata(eventId: UUID, type: String, orderId: UUID, now: Instant, cause: CommandMeta) =
        EventMetadata.newBuilder()
            .setEventId(eventId)
            .setEventType(type)
            .setAggregateType(AGGREGATE_TYPE)
            .setAggregateId(orderId.toString())
            .setOccurredAt(now)
            .setSchemaVersion(1)
            .setCorrelationId(cause.correlationId)
            .setCausationId(cause.eventId.toString())
            .setProducer(PRODUCER)
            .build()

    private fun toContract(reply: PaymentReply, meta: EventMetadata): SpecificRecord = when (reply) {
        is PaymentReply.Authorized -> PaymentAuthorized.newBuilder().setMetadata(meta).setPayload(
            PaymentAuthorizedPayload.newBuilder()
                .setOrderId(reply.orderId).setPaymentId(reply.paymentId)
                .setAmount(MoneyRecord.newBuilder().setAmountMinor(reply.amount.amountMinor).setCurrency(reply.amount.currency).build())
                .setProviderReference(reply.providerReference)
                .setAuthorizedAt(reply.authorizedAt.truncatedTo(ChronoUnit.MILLIS))
                .build(),
        ).build()
        is PaymentReply.Failed -> PaymentFailed.newBuilder().setMetadata(meta).setPayload(
            PaymentFailedPayload.newBuilder()
                .setOrderId(reply.orderId).setPaymentId(reply.paymentId)
                .setReason(PaymentFailureReason.valueOf(reply.reason.name))
                .build(),
        ).build()
        is PaymentReply.Voided -> PaymentVoided.newBuilder().setMetadata(meta).setPayload(
            PaymentVoidedPayload.newBuilder().setOrderId(reply.orderId).setPaymentId(reply.paymentId).build(),
        ).build()
        is PaymentReply.Refunded -> PaymentRefunded.newBuilder().setMetadata(meta).setPayload(
            PaymentRefundedPayload.newBuilder()
                .setOrderId(reply.orderId).setPaymentId(reply.paymentId).setRefundId(reply.refundId)
                .setAmount(MoneyRecord.newBuilder().setAmountMinor(reply.amount.amountMinor).setCurrency(reply.amount.currency).build())
                .setRefundedAt(reply.refundedAt.truncatedTo(ChronoUnit.MILLIS))
                .build(),
        ).build()
    }

    companion object {
        const val TOPIC = "cf.payment.events.v1"
        const val AGGREGATE_TYPE = "payment"
        const val PRODUCER = "payment-service"

        /** W3C traceparent of the current span, or null when no trace is active. */
        fun currentTraceParent(): String? {
            val ctx = Span.current().spanContext
            if (!ctx.isValid) return null
            return "00-${ctx.traceId}-${ctx.spanId}-${if (ctx.isSampled) "01" else "00"}"
        }
    }
}

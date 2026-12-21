package com.commerceflow.ordering.infrastructure.outbox

import com.commerceflow.events.common.EventMetadata
import com.commerceflow.events.inventory.ReleaseInventory
import com.commerceflow.events.inventory.ReleaseInventoryPayload
import com.commerceflow.events.inventory.ReleaseRequestReason
import com.commerceflow.events.inventory.ReserveInventory
import com.commerceflow.events.inventory.ReserveInventoryPayload
import com.commerceflow.events.inventory.ReserveLine
import com.commerceflow.events.order.Actor
import com.commerceflow.events.order.CancellationReason
import com.commerceflow.events.order.OrderCancellationRequested
import com.commerceflow.events.order.OrderCancellationRequestedPayload
import com.commerceflow.events.order.OrderCancelled
import com.commerceflow.events.order.OrderCancelledPayload
import com.commerceflow.events.order.OrderConfirmed
import com.commerceflow.events.order.OrderConfirmedLine
import com.commerceflow.events.order.OrderConfirmedPayload
import com.commerceflow.events.order.OrderCreated
import com.commerceflow.events.order.OrderCreatedLine
import com.commerceflow.events.order.OrderCreatedPayload
import com.commerceflow.events.order.OrderRejected
import com.commerceflow.events.order.OrderRejectedPayload
import com.commerceflow.events.payment.AuthorizePayment
import com.commerceflow.events.payment.AuthorizePaymentPayload
import com.commerceflow.events.payment.VoidPayment
import com.commerceflow.events.payment.VoidPaymentPayload
import com.commerceflow.ordering.application.CancellationOutbox
import com.commerceflow.ordering.application.Cause
import com.commerceflow.ordering.application.SagaOutbox
import com.commerceflow.ordering.domain.CancelledBy
import com.commerceflow.ordering.domain.Money
import com.commerceflow.ordering.domain.Order
import com.commerceflow.ordering.domain.Saga
import com.commerceflow.ordering.domain.SagaAction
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
import com.commerceflow.events.order.RejectionReason as RejectionReasonRecord

/**
 * Writes order events and saga commands to the transactional outbox in the caller's
 * transaction. Every message is keyed by the order id, so all messages of one order stay
 * in order on their topic.
 */
class OutboxSagaWriter(
    private val jdbc: JdbcClient,
    private val serializer: KafkaAvroSerializer,
    private val clock: Clock,
    private val ids: () -> UUID = UUID::randomUUID,
) : SagaOutbox, CancellationOutbox {

    override fun orderCreated(order: Order, cause: Cause) {
        write(EVENTS, "OrderCreated", order.id, cause) { meta ->
            OrderCreated.newBuilder().setMetadata(meta).setPayload(
                OrderCreatedPayload.newBuilder()
                    .setOrderId(order.id).setCustomerId(order.customerId).setQuoteId(order.quoteId).setTotal(money(order.total))
                    .setLines(order.lines.map { OrderCreatedLine.newBuilder().setSku(it.sku).setQuantity(it.quantity).setUnitPrice(money(it.unitPrice)).build() })
                    .build(),
            ).build()
        }
    }

    override fun send(action: SagaAction, order: Order, saga: Saga, cause: Cause) {
        when (action) {
            SagaAction.ReserveStock -> write(INVENTORY_COMMANDS, "ReserveInventory", order.id, cause) { meta ->
                ReserveInventory.newBuilder().setMetadata(meta).setPayload(
                    ReserveInventoryPayload.newBuilder().setOrderId(order.id)
                        .setLines(order.lines.map { ReserveLine.newBuilder().setSku(it.sku).setQuantity(it.quantity).build() }).build(),
                ).build()
            }
            SagaAction.ReleaseStock -> write(INVENTORY_COMMANDS, "ReleaseInventory", order.id, cause) { meta ->
                ReleaseInventory.newBuilder().setMetadata(meta).setPayload(
                    ReleaseInventoryPayload.newBuilder().setOrderId(order.id).setReason(ReleaseRequestReason.SAGA_COMPENSATION).build(),
                ).build()
            }
            SagaAction.AuthorizePayment -> write(PAYMENT_COMMANDS, "AuthorizePayment", order.id, cause) { meta ->
                AuthorizePayment.newBuilder().setMetadata(meta).setPayload(
                    AuthorizePaymentPayload.newBuilder().setOrderId(order.id).setAmount(money(order.total)).build(),
                ).build()
            }
            is SagaAction.VoidPayment -> write(PAYMENT_COMMANDS, "VoidPayment", order.id, cause) { meta ->
                VoidPayment.newBuilder().setMetadata(meta).setPayload(
                    VoidPaymentPayload.newBuilder().setOrderId(order.id).setPaymentId(action.paymentId).build(),
                ).build()
            }
            is SagaAction.Confirm -> write(EVENTS, "OrderConfirmed", order.id, cause) { meta ->
                OrderConfirmed.newBuilder().setMetadata(meta).setPayload(
                    OrderConfirmedPayload.newBuilder()
                        .setOrderId(order.id).setCustomerId(order.customerId)
                        .setReservationId(action.reservationId).setPaymentId(action.paymentId).setTotal(money(order.total))
                        .setLines(order.lines.map { OrderConfirmedLine.newBuilder().setSku(it.sku).setQuantity(it.quantity).setUnitPrice(money(it.unitPrice)).build() })
                        .build(),
                ).build()
            }
            is SagaAction.Reject -> write(EVENTS, "OrderRejected", order.id, cause) { meta ->
                OrderRejected.newBuilder().setMetadata(meta).setPayload(
                    OrderRejectedPayload.newBuilder().setOrderId(order.id).setReason(RejectionReasonRecord.valueOf(action.reason.name)).build(),
                ).build()
            }
        }
    }

    override fun requested(order: Order, cause: Cause) {
        write(EVENTS, "OrderCancellationRequested", order.id, cause) { meta ->
            OrderCancellationRequested.newBuilder().setMetadata(meta)
                .setPayload(OrderCancellationRequestedPayload.newBuilder().setOrderId(order.id).build()).build()
        }
    }

    override fun cancelled(order: Order, by: CancelledBy, cause: Cause) {
        write(EVENTS, "OrderCancelled", order.id, cause) { meta ->
            OrderCancelled.newBuilder().setMetadata(meta).setPayload(
                OrderCancelledPayload.newBuilder().setOrderId(order.id)
                    .setReason(if (by == CancelledBy.STAFF) CancellationReason.STAFF_ACTION else CancellationReason.CUSTOMER_REQUEST)
                    .setCancelledBy(Actor.valueOf(by.name)).build(),
            ).build()
        }
    }

    private fun write(topic: String, type: String, orderId: UUID, cause: Cause, build: (EventMetadata) -> SpecificRecord) {
        val eventId = ids()
        val now = Instant.now(clock).truncatedTo(ChronoUnit.MILLIS)
        val meta = EventMetadata.newBuilder()
            .setEventId(eventId).setEventType(type).setAggregateType(AGGREGATE_TYPE).setAggregateId(orderId.toString())
            .setOccurredAt(now).setSchemaVersion(1).setCorrelationId(cause.correlationId).setCausationId(cause.causationId)
            .setProducer(PRODUCER).build()
        jdbc.sql(
            """
            INSERT INTO outbox (id, aggregate_type, aggregate_id, type, topic, payload, occurred_at, trace_parent)
            VALUES (:id, :aggregateType, :aggregateId, :type, :topic, :payload, :occurredAt, :traceParent)
            """.trimIndent(),
        )
            .param("id", eventId).param("aggregateType", AGGREGATE_TYPE).param("aggregateId", orderId.toString())
            .param("type", type).param("topic", topic)
            .param("payload", serializer.serialize(topic, build(meta)))
            .param("occurredAt", Timestamp.from(now)).param("traceParent", cause.traceParent ?: currentTraceParent())
            .update()
    }

    private fun money(m: Money) = MoneyRecord.newBuilder().setAmountMinor(m.amountMinor).setCurrency(m.currency).build()

    companion object {
        const val EVENTS = "cf.order.events.v1"
        const val INVENTORY_COMMANDS = "cf.inventory.commands.v1"
        const val PAYMENT_COMMANDS = "cf.payment.commands.v1"
        const val AGGREGATE_TYPE = "order"
        const val PRODUCER = "order-service"

        fun currentTraceParent(): String? {
            val ctx = Span.current().spanContext
            if (!ctx.isValid) return null
            return "00-${ctx.traceId}-${ctx.spanId}-${if (ctx.isSampled) "01" else "00"}"
        }
    }
}

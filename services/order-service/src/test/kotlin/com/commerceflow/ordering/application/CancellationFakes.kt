package com.commerceflow.ordering.application

import com.commerceflow.ordering.domain.Address
import com.commerceflow.ordering.domain.Cancellation
import com.commerceflow.ordering.domain.CancellationRepository
import com.commerceflow.ordering.domain.CancellationStatus
import com.commerceflow.ordering.domain.CancelledBy
import com.commerceflow.ordering.domain.Money
import com.commerceflow.ordering.domain.Order
import com.commerceflow.ordering.domain.OrderLine
import com.commerceflow.ordering.domain.OrderRepository
import com.commerceflow.ordering.domain.OrderStatus
import com.commerceflow.ordering.domain.OrderSummary
import com.commerceflow.ordering.domain.RejectionReason
import com.commerceflow.ordering.domain.Shipment
import com.commerceflow.ordering.domain.ShipmentStatus
import java.time.Instant
import java.util.UUID

/** Orders and cancellations in memory, with the same rules as the SQL of the real repositories. */
class FakeStore : OrderRepository, CancellationRepository {
    val orders = mutableMapOf<UUID, Order>()

    override fun insert(order: Order, idempotencyKey: String, requestHash: String) { orders[order.id] = order }
    override fun findByIdempotencyKey(key: String): Pair<Order, String>? = null
    override fun find(id: UUID): Order? = orders[id]
    override fun lock(id: UUID, waitAtMost: java.time.Duration?): Order? = orders[id]
    override fun updateStatus(id: UUID, status: OrderStatus, reason: RejectionReason?, now: Instant) {
        orders.computeIfPresent(id) { _, o -> o.copy(status = status, rejectionReason = reason, updatedAt = now) }
    }
    override fun applyShipment(orderId: UUID, update: Shipment, now: Instant): Boolean {
        val o = orders[orderId] ?: return false
        val known = o.shipment
        if (o.status != OrderStatus.CONFIRMED || (known != null && (known.id != update.id || known.status >= update.status))) return false
        orders[orderId] = o.copy(shipment = Shipment(update.id, update.status, update.carrier ?: known?.carrier, update.trackingNumber ?: known?.trackingNumber))
        return true
    }
    override fun page(limit: Int, after: Pair<Instant, UUID>?, customerId: UUID?) = emptyList<OrderSummary>()

    private fun change(orderId: UUID, f: (Cancellation) -> Cancellation?): Boolean {
        val o = orders[orderId] ?: return false
        val c = o.cancellation ?: return false
        val n = f(c) ?: return false
        orders[orderId] = o.copy(cancellation = n)
        return true
    }

    override fun insertRequested(orderId: UUID, by: CancelledBy, now: Instant) {
        val o = orders.getValue(orderId)
        check(o.cancellation == null) { "one cancellation per order" }
        orders[orderId] = o.copy(cancellation = Cancellation(CancellationStatus.REQUESTED, by, now))
    }
    override fun decide(orderId: UUID, status: CancellationStatus, now: Instant) =
        change(orderId) { c -> c.takeIf { it.status == CancellationStatus.REQUESTED }?.copy(status = status, decidedAt = now) }
    override fun markRefunded(orderId: UUID, refundId: UUID, refundedAt: Instant) =
        change(orderId) { c -> c.takeIf { it.status == CancellationStatus.ACCEPTED && it.refundedAt == null }?.copy(refundId = refundId, refundedAt = refundedAt) }
    override fun markStockReleased(orderId: UUID, at: Instant) =
        change(orderId) { c -> c.takeIf { it.status == CancellationStatus.ACCEPTED && it.stockReleasedAt == null }?.copy(stockReleasedAt = at) }
    override fun countStuck(since: Instant) = 0
}

class RecordingOutbox : CancellationOutbox {
    val events = mutableListOf<String>()
    override fun requested(order: Order, cause: Cause) { events += "requested:${order.id}" }
    override fun cancelled(order: Order, by: CancelledBy, cause: Cause) { events += "cancelled:${order.id}:$by:${cause.causationId}" }
}

class FakeInbox : Inbox {
    val seen = mutableSetOf<Pair<UUID, String>>()
    override fun record(messageId: UUID, consumer: String) = seen.add(messageId to consumer)
}

fun orderOf(
    status: OrderStatus = OrderStatus.CONFIRMED, customerId: UUID? = null, shipment: Shipment? = null, cancellation: Cancellation? = null,
    id: UUID = UUID.randomUUID(), now: Instant = Instant.parse("2026-12-01T10:00:00Z"),
) = Order(
    id, UUID.randomUUID(), "ada@example.com", Address("Ada", "Istiklal 1", null, "Istanbul", "34430", "TR"),
    listOf(OrderLine("SHOE-42", 1, Money(100, "TRY"))), Money(100, "TRY"), status,
    if (status == OrderStatus.REJECTED) RejectionReason.TIMEOUT else null, now, now, customerId, shipment, cancellation,
)

fun shipmentOf(status: ShipmentStatus, id: UUID = UUID.randomUUID()) = Shipment(id, status, "fake", "TRK-1")

package com.commerceflow.ordering.application

import com.commerceflow.ordering.domain.Address
import com.commerceflow.ordering.domain.Money
import com.commerceflow.ordering.domain.Order
import com.commerceflow.ordering.domain.OrderLine
import com.commerceflow.ordering.domain.OrderRepository
import com.commerceflow.ordering.domain.OrderStatus
import com.commerceflow.ordering.domain.RejectionReason
import com.commerceflow.ordering.domain.Shipment
import com.commerceflow.ordering.domain.ShipmentStatus
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import java.time.Clock
import java.time.Instant
import java.time.ZoneOffset
import java.util.UUID

class ShipmentTrackerTest {
    private val now = Instant.parse("2026-12-01T10:00:00Z")
    private val seen = mutableSetOf<Pair<UUID, String>>()
    private var applies = true
    private var stored: Order? = null
    private val applied = mutableListOf<Triple<UUID, Shipment, Instant>>()
    private val orders = object : OrderRepository {
        override fun insert(order: Order, idempotencyKey: String, requestHash: String) = Unit
        override fun findByIdempotencyKey(key: String): Pair<Order, String>? = null
        override fun find(id: UUID): Order? = stored
        override fun updateStatus(id: UUID, status: OrderStatus, reason: RejectionReason?, now: Instant) = Unit
        override fun applyShipment(orderId: UUID, update: Shipment, now: Instant): Boolean { applied += Triple(orderId, update, now); return applies }
        override fun page(limit: Int, after: Pair<Instant, UUID>?, customerId: UUID?) = emptyList<Order>()
    }
    private val inbox = object : Inbox {
        override fun record(messageId: UUID, consumer: String) = seen.add(messageId to consumer)
    }
    private val tracker = ShipmentTracker(orders, inbox, Clock.fixed(now, ZoneOffset.UTC))
    private val reply = ShipmentReply(UUID.randomUUID(), UUID.randomUUID(), Shipment(UUID.randomUUID(), ShipmentStatus.CREATED, null, null))

    private fun order(status: OrderStatus, shipment: Shipment?) = Order(
        reply.orderId, UUID.randomUUID(), "ada@example.com", Address("Ada", "Istiklal 1", null, "Istanbul", "34430", "TR"),
        listOf(OrderLine("SHOE-42", 1, Money(100, "TRY"))), Money(100, "TRY"), status,
        if (status == OrderStatus.REJECTED) RejectionReason.TIMEOUT else null, now, now, shipment = shipment,
    )

    @Test
    fun `a new event is applied with the clock time and recorded in the inbox of this consumer`() {
        assertThat(tracker.onShipment(reply)).isEqualTo(ShipmentOutcome.PROCESSED)
        assertThat(applied).containsExactly(Triple(reply.orderId, reply.shipment, now))
        assertThat(seen).containsExactly(reply.messageId to "order-service.shipment")
    }

    @Test
    fun `a redelivered event is a duplicate and touches nothing`() {
        tracker.onShipment(reply)
        assertThat(tracker.onShipment(reply)).isEqualTo(ShipmentOutcome.DUPLICATE)
        assertThat(applied).hasSize(1)
    }

    @Test
    fun `nothing updated - the reason is told apart`() {
        applies = false
        assertThat(tracker.onShipment(reply)).isEqualTo(ShipmentOutcome.UNKNOWN_ORDER)

        stored = order(OrderStatus.PENDING, null)
        assertThat(tracker.onShipment(reply.copy(messageId = UUID.randomUUID()))).isEqualTo(ShipmentOutcome.NOT_CONFIRMED)

        stored = order(OrderStatus.CONFIRMED, Shipment(UUID.randomUUID(), ShipmentStatus.CREATED, null, null))
        assertThat(tracker.onShipment(reply.copy(messageId = UUID.randomUUID()))).isEqualTo(ShipmentOutcome.OTHER_SHIPMENT)

        stored = order(OrderStatus.CONFIRMED, Shipment(reply.shipment.id, ShipmentStatus.DELIVERED, null, null))
        assertThat(tracker.onShipment(reply.copy(messageId = UUID.randomUUID()))).isEqualTo(ShipmentOutcome.STALE)
    }
}

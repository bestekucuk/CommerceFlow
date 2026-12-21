package com.commerceflow.ordering.application

import com.commerceflow.ordering.domain.Cancellation
import com.commerceflow.ordering.domain.CancellationStatus
import com.commerceflow.ordering.domain.CancelledBy
import com.commerceflow.ordering.domain.OrderStatus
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
    private val store = FakeStore()
    private val inbox = FakeInbox()
    private val tracker = ShipmentTracker(store, store, inbox, Clock.fixed(now, ZoneOffset.UTC))

    private fun reply(order: UUID, status: ShipmentStatus, shipment: UUID = UUID.randomUUID(), messageId: UUID = UUID.randomUUID()) =
        ShipmentReply(messageId, order, Shipment(shipment, status, null, null))

    private fun requested() = Cancellation(CancellationStatus.REQUESTED, CancelledBy.CUSTOMER, now.minusSeconds(5))

    @Test
    fun `a new event is applied`() {
        val o = orderOf().also { store.orders[it.id] = it }
        assertThat(tracker.onShipment(reply(o.id, ShipmentStatus.CREATED))).isEqualTo(ShipmentOutcome.PROCESSED)
        assertThat(store.orders.getValue(o.id).shipment!!.status).isEqualTo(ShipmentStatus.CREATED)
        assertThat(inbox.seen.map { it.second }).containsExactly("order-service.shipment")
    }

    @Test
    fun `a redelivered event is a duplicate and touches nothing`() {
        val o = orderOf().also { store.orders[it.id] = it }
        val r = reply(o.id, ShipmentStatus.CREATED)
        tracker.onShipment(r)
        assertThat(tracker.onShipment(r)).isEqualTo(ShipmentOutcome.DUPLICATE)
    }

    @Test
    fun `nothing updated - the reason is told apart`() {
        assertThat(tracker.onShipment(reply(UUID.randomUUID(), ShipmentStatus.CREATED))).isEqualTo(ShipmentOutcome.UNKNOWN_ORDER)

        val pending = orderOf(OrderStatus.PENDING).also { store.orders[it.id] = it }
        assertThat(tracker.onShipment(reply(pending.id, ShipmentStatus.CREATED))).isEqualTo(ShipmentOutcome.NOT_CONFIRMED)

        val shipment = UUID.randomUUID()
        val o = orderOf(shipment = shipmentOf(ShipmentStatus.DELIVERED, shipment)).also { store.orders[it.id] = it }
        assertThat(tracker.onShipment(reply(o.id, ShipmentStatus.CREATED, UUID.randomUUID()))).isEqualTo(ShipmentOutcome.OTHER_SHIPMENT)
        assertThat(tracker.onShipment(reply(o.id, ShipmentStatus.DISPATCHED, shipment))).isEqualTo(ShipmentOutcome.STALE)
    }

    @Test
    fun `a parcel that has left refuses an open cancellation request`() {
        listOf(ShipmentStatus.DISPATCHED, ShipmentStatus.DELIVERED).forEach { s ->
            val o = orderOf(cancellation = requested()).also { store.orders[it.id] = it }
            assertThat(tracker.onShipment(reply(o.id, s))).isEqualTo(ShipmentOutcome.PROCESSED)
            val c = store.orders.getValue(o.id).cancellation!!
            assertThat(c.status).isEqualTo(CancellationStatus.REFUSED)
            assertThat(c.decidedAt).isEqualTo(now)
            assertThat(store.orders.getValue(o.id).status).isEqualTo(OrderStatus.CONFIRMED)
        }
    }

    @Test
    fun `a created shipment leaves the request open, and an accepted one is never refused`() {
        val open = orderOf(cancellation = requested()).also { store.orders[it.id] = it }
        tracker.onShipment(reply(open.id, ShipmentStatus.CREATED))
        assertThat(store.orders.getValue(open.id).cancellation!!.status).isEqualTo(CancellationStatus.REQUESTED)

        val accepted = orderOf(OrderStatus.CANCELLED, cancellation = requested().copy(status = CancellationStatus.ACCEPTED, decidedAt = now))
            .also { store.orders[it.id] = it }
        // a parcel that left after the refund is its own outcome (needs a human); the order stays as it is
        listOf(ShipmentStatus.DISPATCHED, ShipmentStatus.DELIVERED).forEach {
            assertThat(tracker.onShipment(reply(accepted.id, it))).isEqualTo(ShipmentOutcome.AFTER_CANCELLATION)
        }
        assertThat(store.orders.getValue(accepted.id).cancellation!!.status).isEqualTo(CancellationStatus.ACCEPTED)
        assertThat(store.orders.getValue(accepted.id).status).isEqualTo(OrderStatus.CANCELLED)
        assertThat(store.orders.getValue(accepted.id).shipment).isNull()
        // the shipment's creation arriving late is only not applied
        assertThat(tracker.onShipment(reply(accepted.id, ShipmentStatus.CREATED))).isEqualTo(ShipmentOutcome.NOT_CONFIRMED)
    }
}

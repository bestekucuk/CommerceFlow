package com.commerceflow.ordering.application

import com.commerceflow.ordering.domain.Cancellation
import com.commerceflow.ordering.domain.CancellationStatus
import com.commerceflow.ordering.domain.CancelledBy
import com.commerceflow.ordering.domain.Order
import com.commerceflow.ordering.domain.OrderStatus
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import java.time.Clock
import java.time.Instant
import java.time.ZoneOffset
import java.util.UUID

class CancellationTrackerTest {
    private val now = Instant.parse("2026-12-02T10:00:00Z")
    private val store = FakeStore()
    private val outbox = RecordingOutbox()
    private val tracker = CancellationTracker(store, store, outbox, FakeInbox(), Clock.fixed(now, ZoneOffset.UTC))

    private fun put(status: CancellationStatus?, by: CancelledBy = CancelledBy.CUSTOMER, orderStatus: OrderStatus = OrderStatus.CONFIRMED): Order =
        orderOf(orderStatus, cancellation = status?.let { Cancellation(it, by, now.minusSeconds(5), if (it == CancellationStatus.REQUESTED) null else now) })
            .also { store.orders[it.id] = it }

    @Test
    fun `ShipmentCancelled accepts the request, cancels the order and publishes OrderCancelled once`() {
        val o = put(CancellationStatus.REQUESTED, CancelledBy.STAFF)
        val id = UUID.randomUUID()
        assertThat(tracker.onShipmentCancelled(id, o.id)).isEqualTo(CancellationOutcome.PROCESSED)
        assertThat(store.orders.getValue(o.id).status).isEqualTo(OrderStatus.CANCELLED)
        assertThat(store.orders.getValue(o.id).cancellation!!.status).isEqualTo(CancellationStatus.ACCEPTED)
        assertThat(outbox.events).containsExactly("cancelled:${o.id}:STAFF:$id")

        assertThat(tracker.onShipmentCancelled(id, o.id)).isEqualTo(CancellationOutcome.DUPLICATE)
        assertThat(tracker.onShipmentCancelled(UUID.randomUUID(), o.id)).isEqualTo(CancellationOutcome.STALE) // new id, same answer
        assertThat(outbox.events).hasSize(1)
    }

    @Test
    fun `ShipmentCancelled without an open request changes nothing`() {
        val none = put(null)
        val refused = put(CancellationStatus.REFUSED)
        assertThat(tracker.onShipmentCancelled(UUID.randomUUID(), none.id)).isEqualTo(CancellationOutcome.UNEXPECTED)
        assertThat(tracker.onShipmentCancelled(UUID.randomUUID(), refused.id)).isEqualTo(CancellationOutcome.UNEXPECTED)
        assertThat(tracker.onShipmentCancelled(UUID.randomUUID(), UUID.randomUUID())).isEqualTo(CancellationOutcome.UNKNOWN_ORDER)
        assertThat(store.orders.getValue(none.id).status).isEqualTo(OrderStatus.CONFIRMED)
        assertThat(store.orders.getValue(refused.id).status).isEqualTo(OrderStatus.CONFIRMED)
        assertThat(outbox.events).isEmpty()
    }

    @Test
    fun `refund and stock return are recorded once, in any order, also when repeated`() {
        val o = put(CancellationStatus.ACCEPTED, orderStatus = OrderStatus.CANCELLED)
        val refund = UUID.randomUUID()
        val at = now.minusSeconds(1)

        val stock = UUID.randomUUID()
        assertThat(tracker.onStockReleased(stock, o.id)).isEqualTo(CancellationOutcome.PROCESSED)
        assertThat(tracker.onStockReleased(stock, o.id)).isEqualTo(CancellationOutcome.DUPLICATE)
        assertThat(tracker.onRefunded(UUID.randomUUID(), o.id, refund, at)).isEqualTo(CancellationOutcome.PROCESSED)
        assertThat(tracker.onRefunded(UUID.randomUUID(), o.id, UUID.randomUUID(), now)).isEqualTo(CancellationOutcome.STALE)
        assertThat(tracker.onStockReleased(UUID.randomUUID(), o.id)).isEqualTo(CancellationOutcome.STALE)

        val c = store.orders.getValue(o.id).cancellation!!
        assertThat(c.refundId).isEqualTo(refund)
        assertThat(c.refundedAt).isEqualTo(at) // the first answer wins
        assertThat(c.stockReleasedAt).isEqualTo(now)
    }

    @Test
    fun `answers without an accepted cancellation are ignored`() {
        val requested = put(CancellationStatus.REQUESTED)
        val none = put(null)
        listOf(requested, none).forEach { o ->
            assertThat(tracker.onRefunded(UUID.randomUUID(), o.id, UUID.randomUUID(), now)).isEqualTo(CancellationOutcome.UNEXPECTED)
            assertThat(tracker.onStockReleased(UUID.randomUUID(), o.id)).isEqualTo(CancellationOutcome.UNEXPECTED)
        }
        assertThat(tracker.onRefunded(UUID.randomUUID(), UUID.randomUUID(), UUID.randomUUID(), now)).isEqualTo(CancellationOutcome.UNKNOWN_ORDER)
        assertThat(store.orders.getValue(requested.id).cancellation!!.refundedAt).isNull()
    }
}

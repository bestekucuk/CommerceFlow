package com.commerceflow.ordering.application

import com.commerceflow.ordering.domain.Cancellation
import com.commerceflow.ordering.domain.CancellationStatus
import com.commerceflow.ordering.domain.CancelledBy
import com.commerceflow.ordering.domain.OrderStatus
import com.commerceflow.ordering.domain.ShipmentStatus
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test
import java.time.Clock
import java.time.Instant
import java.time.ZoneOffset
import java.util.UUID

class CancelOrderTest {
    private val now = Instant.parse("2026-12-02T10:00:00Z")
    private val store = FakeStore()
    private val outbox = RecordingOutbox()
    private val cancel = CancelOrder(store, store, outbox, Clock.fixed(now, ZoneOffset.UTC))
    private val owner = UUID.randomUUID()

    private fun put(o: com.commerceflow.ordering.domain.Order) = o.also { store.orders[it.id] = it }

    @Test
    fun `a guest order is cancelled by whoever has the id - as customer`() {
        val o = put(orderOf())
        val result = cancel.handle(o.id, null)!!
        assertThat(result.status).isEqualTo(OrderStatus.CONFIRMED) // shipping decides first
        assertThat(result.cancellation).isEqualTo(Cancellation(CancellationStatus.REQUESTED, CancelledBy.CUSTOMER, now))
        assertThat(outbox.events).containsExactly("requested:${o.id}")
    }

    @Test
    fun `the owner is the customer, staff on somebody else's or a guest order is staff`() {
        val mine = put(orderOf(customerId = owner))
        assertThat(cancel.handle(mine.id, Caller(owner, orderAdmin = false))!!.cancellation!!.cancelledBy).isEqualTo(CancelledBy.CUSTOMER)
        val adminOwn = put(orderOf(customerId = owner))
        assertThat(cancel.handle(adminOwn.id, Caller(owner, orderAdmin = true))!!.cancellation!!.cancelledBy).isEqualTo(CancelledBy.CUSTOMER)
        val theirs = put(orderOf(customerId = owner))
        assertThat(cancel.handle(theirs.id, Caller(UUID.randomUUID(), orderAdmin = true))!!.cancellation!!.cancelledBy).isEqualTo(CancelledBy.STAFF)
        val guest = put(orderOf())
        assertThat(cancel.handle(guest.id, Caller(UUID.randomUUID(), orderAdmin = true))!!.cancellation!!.cancelledBy).isEqualTo(CancelledBy.STAFF)
    }

    @Test
    fun `others do not see a customer's order, nor an unknown one - nothing is written`() {
        val o = put(orderOf(customerId = owner))
        assertThat(cancel.handle(o.id, null)).isNull()
        assertThat(cancel.handle(o.id, Caller(UUID.randomUUID(), orderAdmin = false))).isNull()
        assertThat(cancel.handle(UUID.randomUUID(), Caller(owner, true))).isNull()
        assertThat(outbox.events).isEmpty()
        assertThat(store.orders.getValue(o.id).cancellation).isNull()
    }

    @Test
    fun `a repeat while requested or accepted writes no second event`() {
        val o = put(orderOf())
        cancel.handle(o.id, null)
        assertThat(cancel.handle(o.id, null)!!.cancellation!!.status).isEqualTo(CancellationStatus.REQUESTED)
        store.decide(o.id, CancellationStatus.ACCEPTED, now)
        assertThat(cancel.handle(o.id, null)!!.cancellation!!.status).isEqualTo(CancellationStatus.ACCEPTED)
        store.updateStatus(o.id, OrderStatus.CANCELLED, null, now)
        assertThat(cancel.handle(o.id, null)!!.status).isEqualTo(OrderStatus.CANCELLED)
        assertThat(outbox.events).hasSize(1)
    }

    @Test
    fun `pending and rejected orders are not cancellable`() {
        listOf(OrderStatus.PENDING, OrderStatus.REJECTED).forEach { s ->
            val o = put(orderOf(s))
            assertThatThrownBy { cancel.handle(o.id, null) }.isInstanceOf(OrderNotCancellable::class.java)
        }
        assertThat(outbox.events).isEmpty()
    }

    @Test
    fun `a parcel that has left, or a refused request, is a conflict - a created shipment is not`() {
        listOf(ShipmentStatus.DISPATCHED, ShipmentStatus.DELIVERED).forEach { s ->
            val o = put(orderOf(shipment = shipmentOf(s)))
            assertThatThrownBy { cancel.handle(o.id, null) }.isInstanceOf(OrderAlreadyDispatched::class.java)
        }
        val refused = put(orderOf(cancellation = Cancellation(CancellationStatus.REFUSED, CancelledBy.CUSTOMER, now, now)))
        assertThatThrownBy { cancel.handle(refused.id, null) }.isInstanceOf(OrderAlreadyDispatched::class.java)
        assertThat(outbox.events).isEmpty()

        val created = put(orderOf(shipment = shipmentOf(ShipmentStatus.CREATED)))
        assertThat(cancel.handle(created.id, null)!!.cancellation!!.status).isEqualTo(CancellationStatus.REQUESTED)
    }
}

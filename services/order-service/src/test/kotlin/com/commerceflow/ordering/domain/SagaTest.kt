package com.commerceflow.ordering.domain

import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test
import java.time.Duration
import java.time.Instant
import java.util.UUID

/** Transition table of the order saga (docs/architecture/communication-patterns.md). */
class SagaTest {
    private val t = SagaTimeouts(Duration.ofSeconds(30), Duration.ofSeconds(20))
    private val now = Instant.parse("2026-11-13T10:00:00Z")
    private val order = UUID.randomUUID()
    private val reservation = UUID.randomUUID()
    private val payment = UUID.randomUUID()

    private val stockReserved = SagaInput.StockReserved(reservation, now.plusSeconds(900))

    private fun started() = Saga.start(order, now, t)
    private fun awaitingPayment() = started().saga.on(stockReserved, now, t).saga
    private fun compensatingAfterPaymentTimeout() = awaitingPayment().on(SagaInput.DeadlinePassed, now, t).saga

    @Test
    fun `start reserves stock with a deadline`() {
        val s = started()
        assertThat(s.saga.state).isEqualTo(SagaState.AWAITING_STOCK)
        assertThat(s.saga.deadline).isEqualTo(now + t.step)
        assertThat(s.actions).containsExactly(SagaAction.ReserveStock)
    }

    @Test
    fun `happy path - stock reserved, payment authorized, confirmed`() {
        val p = started().saga.on(stockReserved, now, t)
        assertThat(p.saga.state).isEqualTo(SagaState.AWAITING_PAYMENT)
        assertThat(p.actions).containsExactly(SagaAction.AuthorizePayment)
        val c = p.saga.on(SagaInput.PaymentAuthorized(payment), now, t)
        assertThat(c.saga.state).isEqualTo(SagaState.CONFIRMED)
        assertThat(c.saga.deadline).isNull()
        assertThat(c.actions).containsExactly(SagaAction.Confirm(reservation, payment))
    }

    @Test
    fun `out of stock rejects without compensation`() {
        val r = started().saga.on(SagaInput.StockReservationFailed, now, t)
        assertThat(r.saga.state).isEqualTo(SagaState.REJECTED)
        assertThat(r.actions).containsExactly(SagaAction.Reject(RejectionReason.OUT_OF_STOCK))
    }

    @Test
    fun `stock timeout releases stock, then rejects with TIMEOUT`() {
        val c = started().saga.on(SagaInput.DeadlinePassed, now, t)
        assertThat(c.saga.state).isEqualTo(SagaState.COMPENSATING)
        assertThat(c.actions).containsExactly(SagaAction.ReleaseStock)
        // a late StockReserved changes nothing: the release already sent covers it
        assertThat(c.saga.on(stockReserved, now, t).saga).isEqualTo(c.saga)
        val r = c.saga.on(SagaInput.StockReleased, now, t)
        assertThat(r.saga.state).isEqualTo(SagaState.REJECTED)
        assertThat(r.actions).containsExactly(SagaAction.Reject(RejectionReason.TIMEOUT))
    }

    @Test
    fun `payment failure releases stock, then rejects with PAYMENT_FAILED`() {
        val c = awaitingPayment().on(SagaInput.PaymentFailed, now, t)
        assertThat(c.saga.state).isEqualTo(SagaState.COMPENSATING)
        assertThat(c.actions).containsExactly(SagaAction.ReleaseStock)
        val r = c.saga.on(SagaInput.StockReleased, now, t)
        assertThat(r.actions).containsExactly(SagaAction.Reject(RejectionReason.PAYMENT_FAILED))
    }

    @Test
    fun `payment timeout voids and releases, rejects only after both acknowledgements`() {
        val c = compensatingAfterPaymentTimeout()
        assertThat(c.awaitingPaymentVoid && c.awaitingStockRelease).isTrue()
        val afterRelease = c.on(SagaInput.StockReleased, now, t)
        assertThat(afterRelease.saga.state).isEqualTo(SagaState.COMPENSATING)
        assertThat(afterRelease.actions).isEmpty()
        // late PaymentAuthorized while compensating: ignored, the void covers it
        assertThat(afterRelease.saga.on(SagaInput.PaymentAuthorized(payment), now, t).saga).isEqualTo(afterRelease.saga)
        val done = afterRelease.saga.on(SagaInput.PaymentVoided, now, t)
        assertThat(done.saga.state).isEqualTo(SagaState.REJECTED)
        assertThat(done.actions).containsExactly(SagaAction.Reject(RejectionReason.TIMEOUT))
    }

    @Test
    fun `unacknowledged compensations are sent again at the retry deadline`() {
        val c = compensatingAfterPaymentTimeout()
        val later = now.plusSeconds(25)
        val again = c.on(SagaInput.DeadlinePassed, later, t)
        assertThat(again.saga.state).isEqualTo(SagaState.COMPENSATING)
        assertThat(again.saga.deadline).isEqualTo(later + t.retryDelay(1))
        assertThat(again.saga.attempts).isEqualTo(1)
        assertThat(again.actions).containsExactly(SagaAction.VoidPayment(null), SagaAction.ReleaseStock)
    }

    @Test
    fun `terminal states ignore everything`() {
        val confirmed = awaitingPayment().on(SagaInput.PaymentAuthorized(payment), now, t).saga
        val rejected = started().saga.on(SagaInput.StockReservationFailed, now, t).saga
        listOf(
            stockReserved, SagaInput.StockReservationFailed, SagaInput.StockReleased,
            SagaInput.PaymentAuthorized(payment), SagaInput.PaymentFailed, SagaInput.PaymentVoided, SagaInput.DeadlinePassed,
        ).forEach { input ->
            assertThat(confirmed.on(input, now, t).saga).isEqualTo(confirmed)
            assertThat(rejected.on(input, now, t).saga).isEqualTo(rejected)
        }
    }

    @Test
    fun `replies that do not fit the state change nothing`() {
        val s = started().saga
        listOf(SagaInput.PaymentAuthorized(payment), SagaInput.PaymentFailed, SagaInput.StockReleased, SagaInput.PaymentVoided)
            .forEach { assertThat(s.on(it, now, t).saga).isEqualTo(s) }
    }

    @Test
    fun `an expired reservation while awaiting payment voids the payment instead of confirming`() {
        val c = awaitingPayment().on(SagaInput.StockReleased, now, t)
        assertThat(c.saga.state).isEqualTo(SagaState.COMPENSATING)
        assertThat(c.actions).containsExactly(SagaAction.VoidPayment(null))
        assertThat(c.saga.on(SagaInput.PaymentAuthorized(payment), now, t).saga).isEqualTo(c.saga)
        assertThat(c.saga.on(SagaInput.PaymentVoided, now, t).actions).containsExactly(SagaAction.Reject(RejectionReason.TIMEOUT))
    }

    @Test
    fun `an authorization after the stock hold ended is undone, never confirmed`() {
        // also within the margin: the confirmation would reach inventory too late
        listOf(901L, 880L).forEach { s ->
            assertThat(awaitingPayment().on(SagaInput.PaymentAuthorized(payment), now.plusSeconds(s), t).saga.state).isEqualTo(SagaState.COMPENSATING)
        }
        assertThat(awaitingPayment().on(SagaInput.PaymentAuthorized(payment), now.plusSeconds(860), t).saga.state).isEqualTo(SagaState.CONFIRMED)
        val c = awaitingPayment().on(SagaInput.PaymentAuthorized(payment), now.plusSeconds(901), t)
        assertThat(c.saga.state).isEqualTo(SagaState.COMPENSATING)
        assertThat(c.actions).containsExactly(SagaAction.VoidPayment(payment), SagaAction.ReleaseStock)
    }

    @Test
    fun `compensation retries back off up to a cap`() {
        assertThat(t.retryDelay(0)).isEqualTo(Duration.ofSeconds(20))
        assertThat(t.retryDelay(2)).isEqualTo(Duration.ofSeconds(80))
        assertThat(t.retryDelay(50)).isEqualTo(SagaTimeouts.MAX_RETRY)
        assertThatThrownBy { SagaTimeouts(step = Duration.ofMinutes(10)) }.isInstanceOf(IllegalArgumentException::class.java)
    }
}

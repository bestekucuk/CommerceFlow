package com.commerceflow.ordering.domain

import java.time.Duration
import java.time.Instant
import java.util.UUID

/** States of the order saga (docs/architecture/communication-patterns.md). */
enum class SagaState(val terminal: Boolean = false) {
    AWAITING_STOCK, AWAITING_PAYMENT, COMPENSATING, CONFIRMED(true), REJECTED(true)
}

/** What the saga hears from participants or from its own clock. */
sealed interface SagaInput {
    data class StockReserved(val reservationId: UUID, val expiresAt: Instant) : SagaInput
    data object StockReservationFailed : SagaInput
    data object StockReleased : SagaInput
    data class PaymentAuthorized(val paymentId: UUID) : SagaInput
    data object PaymentFailed : SagaInput
    data object PaymentVoided : SagaInput
    data object DeadlinePassed : SagaInput
}

/** What the saga asks the outside world to do; written to the outbox in the same transaction. */
sealed interface SagaAction {
    data object ReserveStock : SagaAction
    data object ReleaseStock : SagaAction
    data object AuthorizePayment : SagaAction
    data class VoidPayment(val paymentId: UUID?) : SagaAction
    data class Confirm(val reservationId: UUID, val paymentId: UUID) : SagaAction
    data class Reject(val reason: RejectionReason) : SagaAction
}

/** Step deadlines. Must stay well below inventory's reservation TTL (15 min). */
data class SagaTimeouts(val step: Duration = Duration.ofSeconds(30), val compensationRetry: Duration = Duration.ofSeconds(30)) {
    init {
        require(step > Duration.ZERO && step <= MAX_STEP) { "saga step timeout must be in (0, $MAX_STEP]" }
        require(compensationRetry > Duration.ZERO) { "compensation retry must be positive" }
    }

    /** Doubles per attempt, capped: an outage of a participant must not pile up commands. */
    fun retryDelay(attempt: Int): Duration = minOf(compensationRetry.multipliedBy(1L shl attempt.coerceIn(0, 10)), maxOf(MAX_RETRY, compensationRetry))

    companion object {
        val MAX_STEP: Duration = Duration.ofMinutes(5)
        val MAX_RETRY: Duration = Duration.ofMinutes(10)
    }
}

/**
 * Orchestration state of one order (ADR-0009). Pure state machine: [on] returns the new
 * state and the actions to take; replies that do not fit the state (late, duplicate,
 * after a terminal state) change nothing.
 */
data class Saga(
    val orderId: UUID,
    val state: SagaState,
    val deadline: Instant?,
    val reservationId: UUID?,
    val paymentId: UUID?,
    val awaitingStockRelease: Boolean,
    val awaitingPaymentVoid: Boolean,
    val rejectionReason: RejectionReason?,
    /** When inventory's hold ends; after that the stock may belong to someone else. */
    val reservationExpiresAt: Instant? = null,
    /** How often the pending compensations were sent again. */
    val attempts: Int = 0,
    /** W3C traceparent of the request that placed the order (used by timer-driven steps). */
    val traceParent: String? = null,
) {
    /** The next saga (persist it when it differs) and the commands/events to write. */
    data class Step(val saga: Saga, val actions: List<SagaAction>)

    fun on(input: SagaInput, now: Instant, timeouts: SagaTimeouts): Step = when (state) {
        SagaState.AWAITING_STOCK -> when (input) {
            is SagaInput.StockReserved -> Step(
                copy(state = SagaState.AWAITING_PAYMENT, reservationId = input.reservationId, reservationExpiresAt = input.expiresAt, deadline = now + timeouts.step),
                listOf(SagaAction.AuthorizePayment),
            )
            SagaInput.StockReservationFailed -> reject(RejectionReason.OUT_OF_STOCK)
            // no answer from inventory: release whatever may have been reserved
            SagaInput.DeadlinePassed -> compensate(RejectionReason.TIMEOUT, stock = true, payment = false, now, timeouts)
            else -> unchanged()
        }
        SagaState.AWAITING_PAYMENT -> when (input) {
            is SagaInput.PaymentAuthorized ->
                if (reservationExpiresAt != null && !now.isBefore(reservationExpiresAt - HOLD_MARGIN)) {
                    // paid, but the stock hold is (almost) over: never confirm an order without stock
                    copy(paymentId = input.paymentId).compensate(RejectionReason.TIMEOUT, stock = true, payment = true, now, timeouts)
                } else {
                    Step(
                        copy(state = SagaState.CONFIRMED, paymentId = input.paymentId, deadline = null),
                        listOf(SagaAction.Confirm(reservationId!!, input.paymentId)),
                    )
                }
            // inventory ended the hold on its own (expired): only the payment is left to undo
            SagaInput.StockReleased -> compensate(RejectionReason.TIMEOUT, stock = false, payment = true, now, timeouts)
            SagaInput.PaymentFailed -> compensate(RejectionReason.PAYMENT_FAILED, stock = true, payment = false, now, timeouts)
            // no answer from payment: void whatever may have been authorized, release stock
            SagaInput.DeadlinePassed -> compensate(RejectionReason.TIMEOUT, stock = true, payment = true, now, timeouts)
            else -> unchanged()
        }
        SagaState.COMPENSATING -> when (input) {
            SagaInput.StockReleased -> acknowledged(copy(awaitingStockRelease = false))
            SagaInput.PaymentVoided -> acknowledged(copy(awaitingPaymentVoid = false))
            // still waiting: ask again (participants answer idempotently per order)
            SagaInput.DeadlinePassed -> Step(copy(deadline = now + timeouts.retryDelay(attempts + 1), attempts = attempts + 1), pendingActions())
            // late PaymentAuthorized while compensating: the void already sent covers it
            else -> unchanged()
        }
        SagaState.CONFIRMED, SagaState.REJECTED -> unchanged()
    }

    private fun unchanged() = Step(this, emptyList())

    private fun reject(reason: RejectionReason) =
        Step(copy(state = SagaState.REJECTED, deadline = null, rejectionReason = reason), listOf(SagaAction.Reject(reason)))

    private fun compensate(reason: RejectionReason, stock: Boolean, payment: Boolean, now: Instant, timeouts: SagaTimeouts): Step {
        val next = copy(state = SagaState.COMPENSATING, rejectionReason = reason, awaitingStockRelease = stock,
            awaitingPaymentVoid = payment, deadline = now + timeouts.compensationRetry)
        return Step(next, next.pendingActions())
    }

    private fun pendingActions() = buildList {
        if (awaitingPaymentVoid) add(SagaAction.VoidPayment(paymentId))
        if (awaitingStockRelease) add(SagaAction.ReleaseStock)
    }

    /** One compensation was acknowledged; the order is rejected once all are. */
    private fun acknowledged(next: Saga): Step =
        if (!next.awaitingStockRelease && !next.awaitingPaymentVoid) {
            Step(next.copy(state = SagaState.REJECTED, deadline = null), listOf(SagaAction.Reject(next.rejectionReason ?: RejectionReason.TIMEOUT)))
        } else {
            Step(next, emptyList()) // progress recorded, nothing to send
        }

    companion object {
        /** OrderConfirmed must reach inventory before the hold ends: allow for delivery time and clock skew. */
        val HOLD_MARGIN: Duration = Duration.ofSeconds(30)

        fun start(orderId: UUID, now: Instant, timeouts: SagaTimeouts, traceParent: String? = null) = Step(
            Saga(orderId, SagaState.AWAITING_STOCK, now + timeouts.step, null, null, false, false, null, traceParent = traceParent),
            listOf(SagaAction.ReserveStock),
        )
    }
}

interface SagaRepository {
    fun insert(saga: Saga)

    /** Locks the saga row for the transaction. */
    fun lock(orderId: UUID): Saga?

    fun update(saga: Saga)

    /** Order ids of sagas past their deadline (not locked: each is re-checked under its own lock). */
    fun due(now: Instant, limit: Int): List<UUID>

    /** Moves the deadline of a saga that could not be advanced, so it does not block others. */
    fun postpone(orderId: UUID, until: Instant)

    /** Sagas that keep waiting for a compensation after [minAttempts] repeats. */
    fun countStuck(minAttempts: Int): Int
}

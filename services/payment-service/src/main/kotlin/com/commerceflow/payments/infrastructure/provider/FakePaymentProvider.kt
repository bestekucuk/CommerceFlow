package com.commerceflow.payments.infrastructure.provider

import com.commerceflow.payments.domain.Authorization
import com.commerceflow.payments.domain.DeclineReason
import com.commerceflow.payments.domain.Money
import com.commerceflow.payments.domain.PaymentProvider
import com.commerceflow.payments.domain.Refund
import java.util.UUID

/**
 * Deterministic stand-in for a payment provider (ADR-0013), for local runs and tests only:
 * amounts up to [LIMIT_MINOR] are approved, larger ones declined. The reference is derived
 * from the idempotency key, so a repeated call gives the same answer.
 */
class FakePaymentProvider : PaymentProvider {

    override fun authorize(orderId: UUID, amount: Money, idempotencyKey: String): Authorization =
        if (amount.amountMinor <= LIMIT_MINOR) {
            Authorization.Approved("fake-auth-" + UUID.nameUUIDFromBytes(idempotencyKey.toByteArray()))
        } else {
            Authorization.Declined(DeclineReason.DECLINED)
        }

    override fun void(reference: String) {
        // nothing is held by the fake provider
    }

    override fun refund(reference: String, amount: Money, idempotencyKey: String): Refund =
        Refund.Done("fake-refund-" + UUID.nameUUIDFromBytes(idempotencyKey.toByteArray()))

    companion object {
        /** 10 000.00 in minor units of any two-decimal currency. */
        const val LIMIT_MINOR = 1_000_000L
    }
}

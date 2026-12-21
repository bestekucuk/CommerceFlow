package com.commerceflow.payments.infrastructure

import com.commerceflow.payments.infrastructure.config.PaymentConfig
import com.commerceflow.payments.infrastructure.messaging.MessageDecoding
import com.commerceflow.payments.infrastructure.provider.FakePaymentProvider
import io.confluent.kafka.schemaregistry.client.rest.exceptions.RestClientException
import org.apache.avro.InvalidNumberEncodingException
import org.apache.kafka.common.errors.SerializationException
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test
import org.springframework.mock.env.MockEnvironment
import java.io.EOFException
import java.net.ConnectException
import java.net.SocketException

class InfrastructureRulesTest {

    @Test
    fun `the fake provider refuses to start outside local and test (ADR-0013)`() {
        assertThatThrownBy { PaymentConfig().paymentProvider("fake", MockEnvironment()) }
            .isInstanceOf(IllegalStateException::class.java)
        assertThatThrownBy { PaymentConfig().paymentProvider("fake", MockEnvironment().apply { setActiveProfiles("prod") }) }
            .isInstanceOf(IllegalStateException::class.java)
        assertThat(PaymentConfig().paymentProvider("fake", MockEnvironment().apply { setActiveProfiles("json", "local") }))
            .isInstanceOf(FakePaymentProvider::class.java)
        assertThatThrownBy { PaymentConfig().paymentProvider("acme", MockEnvironment().apply { setActiveProfiles("local") }) }
            .isInstanceOf(IllegalStateException::class.java)
    }

    @Test
    fun `registry outages are retried, undecodable payloads are not`() {
        val transient = listOf(
            SerializationException("x", ConnectException("refused")),
            SerializationException("x", SocketException("Connection reset")),
            SerializationException("x", RestClientException("boom", 500, 50001)),
            SerializationException("x", RestClientException("slow", 408, 408)),
        )
        val permanent = listOf(
            SerializationException("Unknown magic byte!"),
            SerializationException("x", RestClientException("Schema not found", 404, 40403)),
            SerializationException("x", EOFException()),
            // Avro's reply to a corrupt varint is an IOException subclass, but no outage: retrying never helps
            SerializationException("Error deserializing Avro message", InvalidNumberEncodingException("Invalid int encoding")),
        )
        transient.forEach { assertThat(MessageDecoding.registryUnavailable(it)).describedAs(it.cause.toString()).isTrue() }
        permanent.forEach { assertThat(MessageDecoding.registryUnavailable(it)).describedAs(it.toString()).isFalse() }
    }

    @Test
    fun `the fake provider is deterministic per idempotency key`() {
        val p = FakePaymentProvider()
        val order = java.util.UUID.randomUUID()
        val money = com.commerceflow.payments.domain.Money(100, "TRY")
        assertThat(p.authorize(order, money, "authorize:$order")).isEqualTo(p.authorize(order, money, "authorize:$order"))
    }

    @Test
    fun `the fake refund is deterministic per idempotency key and differs per order`() {
        val p = FakePaymentProvider()
        val money = com.commerceflow.payments.domain.Money(100, "TRY")
        val a = java.util.UUID.randomUUID()
        val b = java.util.UUID.randomUUID()
        assertThat(p.refund("ref", money, "refund:$a")).isEqualTo(p.refund("ref", money, "refund:$a"))
        assertThat(p.refund("ref", money, "refund:$a")).isInstanceOf(com.commerceflow.payments.domain.Refund.Done::class.java)
        assertThat(p.refund("ref", money, "refund:$a")).isNotEqualTo(p.refund("ref", money, "refund:$b"))
    }
}

package com.commerceflow.ordering.infrastructure

import com.commerceflow.ordering.application.PricingUnavailable
import com.commerceflow.ordering.domain.Money
import com.commerceflow.ordering.infrastructure.pricing.HttpQuoteClient
import com.sun.net.httpserver.HttpServer
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.Test
import org.springframework.http.client.JdkClientHttpRequestFactory
import org.springframework.web.client.RestClient
import java.net.InetSocketAddress
import java.time.Duration
import java.util.UUID

/** The pricing-service contract as order-service relies on it (pricing-service.v1.yaml, Quote). */
class HttpQuoteClientTest {
    private val id = UUID.randomUUID()
    private var status = 200
    private var body = ""
    private var delayMs = 0L
    private val server = HttpServer.create(InetSocketAddress("127.0.0.1", 0), 0).apply {
        createContext("/v1/quotes/") { x ->
            Thread.sleep(delayMs)
            val bytes = body.toByteArray()
            x.responseHeaders.add("Content-Type", if (status == 200) "application/json" else "application/problem+json")
            x.sendResponseHeaders(status, bytes.size.toLong())
            x.responseBody.use { it.write(bytes) }
        }
        start()
    }
    private val client = HttpQuoteClient(
        RestClient.builder().baseUrl("http://127.0.0.1:${server.address.port}")
            .requestFactory(JdkClientHttpRequestFactory().apply { setReadTimeout(Duration.ofMillis(500)) }).build(),
    )

    @AfterEach
    fun stop() = server.stop(0)

    private fun quoteJson(total: Long = 200, currency: String = "TRY") = """{"id":"$id","lines":[{"sku":"SHOE-42","quantity":2,
        "unitPrice":{"amountMinor":100,"currency":"TRY"},"lineTotal":{"amountMinor":200,"currency":"TRY"}}],
        "total":{"amountMinor":$total,"currency":"$currency"},"createdAt":"2026-12-15T00:00:00Z","expiresAt":"2026-12-15T00:15:00Z","expired":false}"""

    @Test
    fun `reads the fields it needs and tolerates the others`() {
        body = quoteJson()
        val q = client.find(id)!!
        assertThat(q.total).isEqualTo(Money(200, "TRY"))
        assertThat(q.lines.single().quantity).isEqualTo(2)
        assertThat(q.expired).isFalse()
    }

    @Test
    fun `404 means unknown, everything else unavailable`() {
        status = 404; body = "{}"
        assertThat(client.find(id)).isNull()
        status = 500
        assertThatThrownBy { client.find(id) }.isInstanceOf(PricingUnavailable::class.java)
        status = 200; body = "not json"
        assertThatThrownBy { client.find(id) }.isInstanceOf(PricingUnavailable::class.java)
        body = quoteJson(currency = "tl")
        assertThatThrownBy { client.find(id) }.isInstanceOf(PricingUnavailable::class.java)
    }

    @Test
    fun `a slow or unreachable pricing-service is unavailable`() {
        body = quoteJson(); delayMs = 1500
        assertThatThrownBy { client.find(id) }.isInstanceOf(PricingUnavailable::class.java)
        server.stop(0)
        assertThatThrownBy { client.find(id) }.isInstanceOf(PricingUnavailable::class.java)
    }
}

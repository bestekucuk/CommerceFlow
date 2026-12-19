package com.commerceflow.ordering.infrastructure.pricing

import com.commerceflow.ordering.application.PricingUnavailable
import com.commerceflow.ordering.application.Quote
import com.commerceflow.ordering.application.QuoteClient
import com.commerceflow.ordering.domain.InconsistentOrder
import com.commerceflow.ordering.domain.Money
import com.fasterxml.jackson.annotation.JsonIgnoreProperties
import org.slf4j.MDC
import org.springframework.web.client.HttpClientErrorException
import org.springframework.web.client.RestClient
import org.springframework.web.client.RestClientException
import java.util.UUID

/**
 * Reads quotes from pricing-service (contracts/openapi/pricing-service.v1.yaml). The
 * RestClient carries connect/read timeouts; any failure other than 404 is "unavailable"
 * and the order is not created (503 to the client, nothing persisted).
 */
class HttpQuoteClient(http: RestClient) : QuoteClient {

    // Body read completely before parsing: the read timeout also covers the body, and a slow first
    // JSON parse after a start must not look like a slow pricing-service.
    private val http = http.mutate().bufferContent { _, _ -> true }.build()

    // only the fields order-service needs; the quote has more (lineTotal, createdAt, ...)
    @JsonIgnoreProperties(ignoreUnknown = true)
    data class MoneyDto(val amountMinor: Long, val currency: String)

    @JsonIgnoreProperties(ignoreUnknown = true)
    data class LineDto(val sku: String, val quantity: Int, val unitPrice: MoneyDto)

    @JsonIgnoreProperties(ignoreUnknown = true)
    data class QuoteDto(val id: UUID, val lines: List<LineDto>, val total: MoneyDto, val expired: Boolean)

    override fun find(quoteId: UUID): Quote? {
        val dto: QuoteDto = try {
            http.get().uri("/v1/quotes/{id}", quoteId)
                .headers { h -> MDC.get("correlation_id")?.let { h.set("X-Correlation-Id", it) } }
                .retrieve().body(QuoteDto::class.java)
                ?: throw PricingUnavailable(IllegalStateException("empty quote response"))
        } catch (e: HttpClientErrorException.NotFound) {
            return null
        } catch (e: RestClientException) {
            throw PricingUnavailable(e)
        }
        return try {
            Quote(
                id = dto.id,
                lines = dto.lines.map { Quote.Line(it.sku, it.quantity, Money(it.unitPrice.amountMinor, it.unitPrice.currency)) },
                total = Money(dto.total.amountMinor, dto.total.currency),
                expired = dto.expired,
            )
        } catch (e: InconsistentOrder) {
            throw PricingUnavailable(e)
        }
    }
}

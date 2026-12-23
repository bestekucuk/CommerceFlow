package com.commerceflow.ordering.presentation

import com.commerceflow.ordering.application.CancelOrder
import com.commerceflow.ordering.application.Caller
import com.commerceflow.ordering.application.GetOrders
import com.commerceflow.ordering.application.IdempotencyKeyReuse
import com.commerceflow.ordering.application.NothingToPay
import com.commerceflow.ordering.application.OrderAlreadyDispatched
import com.commerceflow.ordering.application.OrderNotCancellable
import com.commerceflow.ordering.application.PlaceOrder
import com.commerceflow.ordering.application.PlaceOrderCommand
import com.commerceflow.ordering.application.PricingUnavailable
import com.commerceflow.ordering.application.QuoteExpired
import com.commerceflow.ordering.application.UnknownQuote
import com.commerceflow.ordering.domain.Address
import com.commerceflow.ordering.domain.InvalidOrder
import com.commerceflow.ordering.domain.Money
import com.commerceflow.ordering.domain.Order
import com.commerceflow.ordering.domain.OrderStatus
import com.commerceflow.ordering.domain.OrderSummary
import jakarta.servlet.FilterChain
import jakarta.servlet.http.HttpServletRequest
import jakarta.servlet.http.HttpServletResponse
import org.slf4j.LoggerFactory
import org.slf4j.MDC
import org.springframework.core.Ordered
import org.springframework.core.annotation.Order as SpringOrder
import org.springframework.dao.CannotAcquireLockException
import org.springframework.http.HttpStatus
import org.springframework.http.ProblemDetail
import org.springframework.http.ResponseEntity
import org.springframework.http.converter.HttpMessageNotReadableException
import org.springframework.security.access.AccessDeniedException
import org.springframework.security.oauth2.server.resource.authentication.JwtAuthenticationToken
import org.springframework.stereotype.Component
import org.springframework.web.bind.MissingRequestHeaderException
import org.springframework.web.bind.annotation.ExceptionHandler
import org.springframework.web.bind.annotation.GetMapping
import org.springframework.web.bind.annotation.PathVariable
import org.springframework.web.bind.annotation.PostMapping
import org.springframework.web.bind.annotation.RequestBody
import org.springframework.web.bind.annotation.RequestHeader
import org.springframework.web.bind.annotation.RequestMapping
import org.springframework.web.bind.annotation.RequestParam
import org.springframework.web.bind.annotation.RestController
import org.springframework.web.bind.annotation.RestControllerAdvice
import org.springframework.web.filter.OncePerRequestFilter
import org.springframework.web.method.annotation.MethodArgumentTypeMismatchException
import java.net.URI
import java.time.Instant
import java.util.Base64
import java.util.UUID

data class AddressDto(val name: String?, val line1: String?, val line2: String? = null, val city: String?, val postalCode: String?, val country: String?)
data class CreateOrderRequest(val quoteId: UUID?, val email: String?, val shippingAddress: AddressDto?)
data class MoneyDto(val amountMinor: Long, val currency: String)
data class LineDto(val sku: String, val quantity: Int, val unitPrice: MoneyDto, val lineTotal: MoneyDto)
data class ShipmentDto(val status: String, val carrier: String?, val trackingNumber: String?)
data class CancellationDto(val status: String, val requestedAt: Instant, val refundedAt: Instant?)
data class OrderDto(
    val orderId: UUID, val status: String, val rejectionReason: String?, val lines: List<LineDto>, val total: MoneyDto,
    val email: String, val createdAt: Instant, val updatedAt: Instant, val shipment: ShipmentDto? = null, val cancellation: CancellationDto? = null,
) {
    companion object {
        private fun m(x: Money) = MoneyDto(x.amountMinor, x.currency)
        fun of(o: Order) = OrderDto(
            o.id, o.status.name, o.rejectionReason?.name,
            o.lines.map { LineDto(it.sku, it.quantity, m(it.unitPrice), m(it.lineTotal)) },
            m(o.total), o.email, o.createdAt, o.updatedAt,
            // nobody should see a parcel that will not come
            o.shipment?.takeIf { o.status != OrderStatus.CANCELLED }?.let { ShipmentDto(it.status.name, it.carrier, it.trackingNumber) },
            o.cancellation?.let { CancellationDto(it.status.name, it.requestedAt, it.refundedAt) },
        )
    }
}

/** List view: no personal data. */
data class OrderSummaryDto(
    val orderId: UUID, val status: String, val rejectionReason: String?, val total: MoneyDto, val itemCount: Int,
    val createdAt: Instant, val updatedAt: Instant,
) {
    companion object {
        fun of(o: OrderSummary) = OrderSummaryDto(
            o.id, o.status.name, o.rejectionReason?.name, MoneyDto(o.total.amountMinor, o.total.currency),
            o.itemCount, o.createdAt, o.updatedAt,
        )
    }
}
data class OrderPage(val items: List<OrderSummaryDto>, val nextCursor: String?)

/** Orders API (contracts/openapi/order-service.v1.yaml). Access rules: SecurityConfig and GetOrders. */
@RestController
@RequestMapping("/v1/orders")
class OrderController(private val placeOrder: PlaceOrder, private val getOrders: GetOrders, private val cancelOrder: CancelOrder) {
    private val log = LoggerFactory.getLogger(javaClass)

    @PostMapping
    fun create(@RequestHeader("Idempotency-Key") key: String, @RequestBody body: CreateOrderRequest, auth: JwtAuthenticationToken?): ResponseEntity<OrderDto> {
        if (!KEY.matches(key)) throw InvalidRequest("Idempotency-Key must be 8-64 of A-Z a-z 0-9 _ -")
        val a = body.shippingAddress ?: throw InvalidRequest("shippingAddress is required")
        val result = placeOrder.handle(
            PlaceOrderCommand(
                idempotencyKey = key,
                quoteId = body.quoteId ?: throw InvalidRequest("quoteId is required"),
                email = body.email ?: throw InvalidRequest("email is required"),
                address = Address(
                    a.name ?: throw InvalidRequest("shippingAddress.name is required"),
                    a.line1 ?: throw InvalidRequest("shippingAddress.line1 is required"),
                    a.line2,
                    a.city ?: throw InvalidRequest("shippingAddress.city is required"),
                    a.postalCode ?: throw InvalidRequest("shippingAddress.postalCode is required"),
                    a.country ?: throw InvalidRequest("shippingAddress.country is required"),
                ),
                customerId = auth?.caller()?.customerId,
            ),
        )
        if (result.created) log.info("order placed orderId={} lines={} total={} {}", result.order.id, result.order.lines.size, result.order.total.amountMinor, result.order.total.currency)
        return ResponseEntity.accepted().location(URI.create("/v1/orders/${result.order.id}")).body(OrderDto.of(result.order))
    }

    @GetMapping("/{id}")
    fun get(@PathVariable id: UUID, auth: JwtAuthenticationToken?): OrderDto = getOrders.one(id, auth?.caller())?.let(OrderDto::of) ?: throw NotFound()

    /** Asks to cancel a confirmed order; the order is cancelled only after shipping-service agrees (ADR-0016). */
    @PostMapping("/{id}/cancellation")
    fun cancel(@PathVariable id: UUID, auth: JwtAuthenticationToken?): ResponseEntity<OrderDto> {
        val order = cancelOrder.handle(id, auth?.caller()) ?: throw NotFound()
        return ResponseEntity.accepted().location(URI.create("/v1/orders/$id")).body(OrderDto.of(order))
    }

    @GetMapping
    fun list(@RequestParam(defaultValue = "20") limit: Int, @RequestParam(required = false) cursor: String?, auth: JwtAuthenticationToken): OrderPage {
        if (limit !in 1..100) throw InvalidRequest("limit must be 1..100")
        val after = cursor?.let(::decodeCursor)
        val page = getOrders.page(limit, after, auth.caller())
        val next = if (page.hasMore) page.items.last().let { encodeCursor(it.createdAt, it.id) } else null
        return OrderPage(page.items.map(OrderSummaryDto::of), next)
    }

    /** The token is already validated; a subject that is not a user id has no business here (403). */
    private fun JwtAuthenticationToken.caller() = Caller(
        customerId = try { UUID.fromString(token.subject.orEmpty()) } catch (e: IllegalArgumentException) { throw AccessDeniedException("unexpected subject") },
        orderAdmin = authorities.any { it.authority == "ROLE_order-admin" },
    )

    private fun encodeCursor(at: Instant, id: UUID) =
        Base64.getUrlEncoder().withoutPadding().encodeToString("${at.epochSecond}.${at.nano}.$id".toByteArray())

    private fun decodeCursor(c: String): Pair<Instant, UUID> = try {
        val (s, n, id) = String(Base64.getUrlDecoder().decode(c)).split(".", limit = 3)
        require(s.toLong() in 0..MAX_EPOCH_SECOND && n.toInt() in 0..999_999_999)
        Instant.ofEpochSecond(s.toLong(), n.toLong()) to UUID.fromString(id)
    } catch (e: Exception) {
        throw InvalidRequest("invalid cursor")
    }

    companion object {
        private const val MAX_EPOCH_SECOND = 253_402_300_799L // 9999-12-31
        private val KEY = Regex("^[A-Za-z0-9_-]{8,64}$")
    }
}

class InvalidRequest(message: String) : RuntimeException(message)
class NotFound : RuntimeException("order not found")

/** Accepts `X-Correlation-Id` (or creates one), echoes it and puts it in the logging MDC. */
@Component
@SpringOrder(Ordered.HIGHEST_PRECEDENCE)
class CorrelationIdFilter : OncePerRequestFilter() {
    override fun doFilterInternal(request: HttpServletRequest, response: HttpServletResponse, chain: FilterChain) {
        val incoming = request.getHeader(HEADER)
        val id = if (incoming != null && VALID.matches(incoming)) incoming else UUID.randomUUID().toString()
        request.setAttribute(ATTRIBUTE, id)
        response.setHeader(HEADER, id)
        MDC.put("correlation_id", id)
        try {
            chain.doFilter(request, response)
        } finally {
            MDC.remove("correlation_id")
        }
    }

    companion object {
        const val HEADER = "X-Correlation-Id"
        private const val ATTRIBUTE = "commerceflow.correlationId"
        private val VALID = Regex("^[A-Za-z0-9._-]{1,64}$")
        fun current(request: HttpServletRequest): String = request.getAttribute(ATTRIBUTE) as String? ?: UUID.randomUUID().toString()
    }
}

/** RFC 9457 problem details, ordered before Spring Boot's own handler. Never exposes internals. */
@RestControllerAdvice
@SpringOrder(Ordered.HIGHEST_PRECEDENCE)
class ProblemHandler {
    @ExceptionHandler(
        InvalidRequest::class, InvalidOrder::class, HttpMessageNotReadableException::class,
        MethodArgumentTypeMismatchException::class, MissingRequestHeaderException::class,
    )
    fun badRequest(e: Exception, r: HttpServletRequest) = problem(HttpStatus.BAD_REQUEST, "invalid-request", "Invalid request",
        if (e is InvalidRequest || e is InvalidOrder || e is MissingRequestHeaderException) e.message else "Malformed request body or parameter", r)

    @ExceptionHandler(NotFound::class)
    fun notFound(e: NotFound, r: HttpServletRequest) = problem(HttpStatus.NOT_FOUND, "not-found", "Order not found", null, r)

    @ExceptionHandler(OrderNotCancellable::class)
    fun notCancellable(e: OrderNotCancellable, r: HttpServletRequest) =
        problem(HttpStatus.CONFLICT, "order-not-cancellable", "Order cannot be cancelled", "Only a confirmed order can be cancelled", r)

    @ExceptionHandler(OrderAlreadyDispatched::class)
    fun alreadyDispatched(e: OrderAlreadyDispatched, r: HttpServletRequest) =
        problem(HttpStatus.CONFLICT, "order-already-dispatched", "Order already dispatched", "The parcel has already left; the order can no longer be cancelled", r)

    @ExceptionHandler(CannotAcquireLockException::class)
    fun busy(e: CannotAcquireLockException, r: HttpServletRequest) =
        problem(HttpStatus.SERVICE_UNAVAILABLE, "order-busy", "Order is busy", "The order is being changed right now; retry in a moment", r)

    @ExceptionHandler(UnknownQuote::class)
    fun unknownQuote(e: UnknownQuote, r: HttpServletRequest) =
        problem(HttpStatus.UNPROCESSABLE_CONTENT, "unknown-quote", "Quote not found", "Create a new quote and retry", r)

    @ExceptionHandler(QuoteExpired::class)
    fun quoteExpired(e: QuoteExpired, r: HttpServletRequest) =
        problem(HttpStatus.UNPROCESSABLE_CONTENT, "quote-expired", "Quote expired", "Create a new quote and retry", r)

    @ExceptionHandler(NothingToPay::class)
    fun nothingToPay(e: NothingToPay, r: HttpServletRequest) =
        problem(HttpStatus.UNPROCESSABLE_CONTENT, "zero-total", "Order total is zero", "Orders without a payable amount are not supported", r)

    @ExceptionHandler(IdempotencyKeyReuse::class)
    fun keyReuse(e: IdempotencyKeyReuse, r: HttpServletRequest) =
        problem(HttpStatus.UNPROCESSABLE_CONTENT, "idempotency-key-reuse", "Idempotency-Key already used", "Use a new key for a different order", r)

    @ExceptionHandler(PricingUnavailable::class)
    fun pricing(e: PricingUnavailable, r: HttpServletRequest) =
        problem(HttpStatus.SERVICE_UNAVAILABLE, "pricing-unavailable", "Pricing unavailable", "Nothing was created; retry later", r)

    private fun problem(status: HttpStatus, type: String, title: String, detail: String?, r: HttpServletRequest) =
        ProblemDetail.forStatus(status).apply {
            this.type = URI.create("https://commerceflow.dev/problems/$type")
            this.title = title
            this.detail = detail
            setProperty("correlationId", CorrelationIdFilter.current(r))
        }
}

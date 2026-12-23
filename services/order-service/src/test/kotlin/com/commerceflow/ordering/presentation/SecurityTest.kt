package com.commerceflow.ordering.presentation

import com.commerceflow.ordering.application.CancelOrder
import com.commerceflow.ordering.application.Caller
import com.commerceflow.ordering.application.GetOrders
import com.commerceflow.ordering.application.OrderAlreadyDispatched
import com.commerceflow.ordering.application.OrderNotCancellable
import com.commerceflow.ordering.application.OrderSlice
import com.commerceflow.ordering.application.PlaceOrder
import com.commerceflow.ordering.application.orderOf
import com.commerceflow.ordering.application.shipmentOf
import com.commerceflow.ordering.domain.Cancellation
import com.commerceflow.ordering.domain.CancellationStatus
import com.commerceflow.ordering.domain.CancelledBy
import com.commerceflow.ordering.domain.OrderStatus
import com.commerceflow.ordering.domain.ShipmentStatus
import org.mockito.Mockito
import com.commerceflow.ordering.infrastructure.config.SecurityConfig
import com.commerceflow.ordering.support.TestTokens
import org.junit.jupiter.api.DynamicTest
import org.junit.jupiter.api.DynamicTest.dynamicTest
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.TestFactory
import org.mockito.Mockito.verify
import org.springframework.beans.factory.annotation.Autowired
import org.springframework.boot.webmvc.test.autoconfigure.WebMvcTest
import org.springframework.test.context.bean.override.mockito.MockitoBean
import org.springframework.context.annotation.Import
import org.springframework.http.HttpMethod
import org.springframework.http.MediaType
import org.springframework.test.context.DynamicPropertyRegistry
import org.springframework.test.context.DynamicPropertySource
import org.springframework.test.web.servlet.MockMvc
import org.springframework.test.web.servlet.request.MockMvcRequestBuilders.request
import org.springframework.test.web.servlet.result.MockMvcResultMatchers.content
import org.springframework.test.web.servlet.result.MockMvcResultMatchers.header
import org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath
import org.springframework.test.web.servlet.result.MockMvcResultMatchers.status
import java.time.Instant
import java.util.Base64
import java.util.UUID

/** Who may call what (no Docker): real filter chain and real token validation against a test JWKS. */
@WebMvcTest
@Import(SecurityConfig::class)
class SecurityTest {

    companion object {
        @JvmStatic
        @DynamicPropertySource
        fun auth(registry: DynamicPropertyRegistry) = TestTokens.register(registry)
    }

    @Autowired lateinit var mvc: MockMvc
    @MockitoBean lateinit var placeOrder: PlaceOrder
    @MockitoBean lateinit var getOrders: GetOrders
    @MockitoBean lateinit var cancelOrder: CancelOrder

    private fun call(method: HttpMethod, path: String, token: String? = null, body: String? = null) = mvc.perform(
        request(method, path).apply {
            header("Idempotency-Key", "key-00000001")
            token?.let { header("Authorization", "Bearer $it") }
            body?.let { contentType(MediaType.APPLICATION_JSON).content(it) }
        },
    )

    private val guestOrder = """{"quoteId":"${UUID.randomUUID()}","email":"a@example.com"}"""

    @Test
    fun `guests may order and read by id, but not with a bad token`() {
        // 400 (no address) = the request passed security and reached the controller
        call(HttpMethod.POST, "/v1/orders", body = guestOrder).andExpect(status().isBadRequest)
        call(HttpMethod.POST, "/v1/orders", TestTokens.token("customer"), guestOrder).andExpect(status().isBadRequest)
        call(HttpMethod.GET, "/v1/orders/${UUID.randomUUID()}").andExpect(status().isNotFound)
        val expired = TestTokens.token("customer", expiresAt = Instant.now().minusSeconds(300))
        call(HttpMethod.POST, "/v1/orders", expired, guestOrder).andExpect(status().isUnauthorized)
        call(HttpMethod.GET, "/v1/orders/${UUID.randomUUID()}", expired).andExpect(status().isUnauthorized)
    }

    @Test
    fun `the list needs a role and passes on who is asking`() {
        val customer = UUID.randomUUID()
        val staff = UUID.randomUUID()
        val empty = OrderSlice(emptyList(), hasMore = false)
        Mockito.doReturn(empty).`when`(getOrders).page(20, null, Caller(customer, orderAdmin = false))
        Mockito.doReturn(empty).`when`(getOrders).page(20, null, Caller(staff, orderAdmin = true))
        call(HttpMethod.GET, "/v1/orders", TestTokens.token("customer", subject = customer.toString())).andExpect(status().isOk)
        verify(getOrders).page(20, null, Caller(customer, orderAdmin = false))
        call(HttpMethod.GET, "/v1/orders", TestTokens.token("customer", "order-admin", subject = staff.toString())).andExpect(status().isOk)
        verify(getOrders).page(20, null, Caller(staff, orderAdmin = true))
        listOf(TestTokens.token(), TestTokens.token("catalog-admin"), TestTokens.token("customer", subject = "not-a-uuid")).forEach {
            call(HttpMethod.GET, "/v1/orders", it).andExpect(status().isForbidden)
                .andExpect(jsonPath("$.type").value("https://commerceflow.dev/problems/forbidden"))
        }
    }

    @TestFactory
    fun `a list request with a bad limit or cursor is 400 and reads nothing`(): List<DynamicTest> {
        fun b64(s: String) = Base64.getUrlEncoder().withoutPadding().encodeToString(s.toByteArray())
        val id = UUID.randomUUID()
        return listOf(
            "limit=0", "limit=-1", "limit=101", "limit=abc",
            "cursor=", "cursor=not*base64", "cursor=${b64("only-one-part")}", "cursor=${b64("1.2")}",
            "cursor=${b64("1.2.not-a-uuid")}", "cursor=${b64("x.0.$id")}", "cursor=${b64("-1.0.$id")}",
            "cursor=${b64("1.1000000000.$id")}", "cursor=${b64("99999999999999.0.$id")}",
        ).map { query ->
            dynamicTest(query) {
                call(HttpMethod.GET, "/v1/orders?$query", TestTokens.token("customer")).andExpect(status().isBadRequest)
                    .andExpect(jsonPath("$.type").value("https://commerceflow.dev/problems/invalid-request"))
                Mockito.verifyNoInteractions(getOrders)
            }
        }
    }

    private val cancelPath = "/v1/orders/%s/cancellation"

    @Test
    fun `a guest may ask to cancel - the answer is 202 with the order and its Location`() {
        val order = orderOf(cancellation = Cancellation(CancellationStatus.REQUESTED, CancelledBy.CUSTOMER, Instant.parse("2026-12-02T10:00:00Z")))
        Mockito.doReturn(order).`when`(cancelOrder).handle(order.id, null)
        call(HttpMethod.POST, cancelPath.format(order.id)).andExpect(status().isAccepted)
            .andExpect(header().string("Location", "/v1/orders/${order.id}"))
            .andExpect(jsonPath("$.status").value("CONFIRMED"))
            .andExpect(jsonPath("$.cancellation.status").value("REQUESTED"))
            .andExpect(jsonPath("$.cancellation.refundedAt").doesNotExist())
    }

    @Test
    fun `a signed-in caller is passed on, a cancelled order shows no parcel`() {
        val customer = UUID.randomUUID()
        val order = orderOf(OrderStatus.CANCELLED, customerId = customer, shipment = shipmentOf(ShipmentStatus.CREATED),
            cancellation = Cancellation(CancellationStatus.ACCEPTED, CancelledBy.STAFF, Instant.parse("2026-12-02T10:00:00Z")))
        Mockito.doReturn(order).`when`(cancelOrder).handle(order.id, Caller(customer, orderAdmin = true))
        call(HttpMethod.POST, cancelPath.format(order.id), TestTokens.token("customer", "order-admin", subject = customer.toString()))
            .andExpect(status().isAccepted)
            .andExpect(jsonPath("$.status").value("CANCELLED"))
            .andExpect(jsonPath("$.shipment").value(org.hamcrest.Matchers.nullValue()))
            .andExpect(jsonPath("$.cancellation.status").value("ACCEPTED"))
    }

    @Test
    fun `cancel - bad token is 401, a subject that is no user id is 403, an unseen order is 404`() {
        val id = UUID.randomUUID()
        val expired = TestTokens.token("customer", expiresAt = Instant.now().minusSeconds(300))
        call(HttpMethod.POST, cancelPath.format(id), expired).andExpect(status().isUnauthorized)
            .andExpect(jsonPath("$.type").value("https://commerceflow.dev/problems/unauthenticated"))
        call(HttpMethod.POST, cancelPath.format(id), "abc.def.ghi").andExpect(status().isUnauthorized)
        call(HttpMethod.POST, cancelPath.format(id), TestTokens.token("customer", subject = "not-a-uuid")).andExpect(status().isForbidden)
            .andExpect(jsonPath("$.type").value("https://commerceflow.dev/problems/forbidden"))
        // the use case answers null: unknown order, or a customer's order of somebody else
        call(HttpMethod.POST, cancelPath.format(id), TestTokens.token("customer")).andExpect(status().isNotFound)
            .andExpect(jsonPath("$.type").value("https://commerceflow.dev/problems/not-found"))
        call(HttpMethod.POST, cancelPath.format("not-a-uuid")).andExpect(status().isBadRequest)
    }

    @Test
    fun `cancel - 409 tells apart an order that cannot be cancelled and a parcel that has left`() {
        val notCancellable = UUID.randomUUID()
        val dispatched = UUID.randomUUID()
        Mockito.doThrow(OrderNotCancellable()).`when`(cancelOrder).handle(notCancellable, null)
        Mockito.doThrow(OrderAlreadyDispatched()).`when`(cancelOrder).handle(dispatched, null)
        call(HttpMethod.POST, cancelPath.format(notCancellable)).andExpect(status().isConflict)
            .andExpect(content().contentTypeCompatibleWith(MediaType.APPLICATION_PROBLEM_JSON))
            .andExpect(jsonPath("$.type").value("https://commerceflow.dev/problems/order-not-cancellable"))
            .andExpect(jsonPath("$.correlationId").isNotEmpty)
        call(HttpMethod.POST, cancelPath.format(dispatched)).andExpect(status().isConflict)
            .andExpect(jsonPath("$.type").value("https://commerceflow.dev/problems/order-already-dispatched"))
    }

    @Test
    fun `cancel accepts only POST`() {
        call(HttpMethod.GET, cancelPath.format(UUID.randomUUID()), TestTokens.token("order-admin")).andExpect(status().isForbidden)
        call(HttpMethod.DELETE, cancelPath.format(UUID.randomUUID()), TestTokens.token("order-admin")).andExpect(status().isForbidden)
    }

    @Test
    fun `unknown paths are refused`() {
        call(HttpMethod.GET, "/v1/other").andExpect(status().isUnauthorized)
        call(HttpMethod.DELETE, "/v1/orders", TestTokens.token("order-admin")).andExpect(status().isForbidden)
        call(HttpMethod.GET, "/actuator/env", TestTokens.token("order-admin")).andExpect(status().isForbidden)
    }

    /** Every way a token can be wrong. */
    private fun badTokens(): Map<String, String?> = mapOf(
        "none" to null,
        "garbage" to "abc.def.ghi",
        "expired" to TestTokens.token("order-admin", expiresAt = Instant.now().minusSeconds(300)),
        "without expiry" to TestTokens.token("order-admin", expiresAt = null),
        "for another service" to TestTokens.token("order-admin", audience = "other-service"),
        "from another issuer" to TestTokens.token("order-admin", issuer = "http://evil.test/realms/commerceflow"),
        "signed with another key" to TestTokens.token("order-admin", forged = true),
        "HS256 with the public key" to TestTokens.hmacToken("order-admin"),
    )

    /** On the protected operation. */
    @TestFactory
    fun `bad tokens are 401`(): List<DynamicTest> = badTokens().map { (name, token) ->
        dynamicTest(name) {
            call(HttpMethod.GET, "/v1/orders", token, null)
                .andExpect(status().isUnauthorized)
                .andExpect(header().exists("WWW-Authenticate"))
                .andExpect(content().contentTypeCompatibleWith(MediaType.APPLICATION_PROBLEM_JSON))
                .andExpect(jsonPath("$.type").value("https://commerceflow.dev/problems/unauthenticated"))
                .andExpect(jsonPath("$.correlationId").isNotEmpty)
        }
    }

    /** Cancelling is open to guests, so a bad token must not fall back to the guest rule: 401, and the order is not touched. */
    @TestFactory
    fun `bad tokens are 401 on the cancellation of a guest order`(): List<DynamicTest> = badTokens().filterKeys { it != "none" }.map { (name, token) -> // no token at all is the guest
        dynamicTest(name) {
            val guest = orderOf()
            Mockito.doReturn(guest).`when`(cancelOrder).handle(guest.id, null)
            call(HttpMethod.POST, cancelPath.format(guest.id), token)
                .andExpect(status().isUnauthorized)
                .andExpect(jsonPath("$.type").value("https://commerceflow.dev/problems/unauthenticated"))
            Mockito.verifyNoInteractions(cancelOrder)
        }
    }

    @Test
    fun `cancel - a row lock that stays taken is 503 and the caller may retry`() {
        val id = UUID.randomUUID()
        Mockito.doThrow(org.springframework.dao.CannotAcquireLockException("lock timeout")).`when`(cancelOrder).handle(id, null)
        call(HttpMethod.POST, cancelPath.format(id)).andExpect(status().isServiceUnavailable)
            .andExpect(jsonPath("$.type").value("https://commerceflow.dev/problems/order-busy"))
            .andExpect(jsonPath("$.correlationId").isNotEmpty)
    }
}

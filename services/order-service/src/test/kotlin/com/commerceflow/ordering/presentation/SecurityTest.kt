package com.commerceflow.ordering.presentation

import com.commerceflow.ordering.application.Caller
import com.commerceflow.ordering.application.GetOrders
import com.commerceflow.ordering.application.PlaceOrder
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
        call(HttpMethod.GET, "/v1/orders", TestTokens.token("customer", subject = customer.toString())).andExpect(status().isOk)
        verify(getOrders).page(20, null, Caller(customer, orderAdmin = false))
        val staff = UUID.randomUUID()
        call(HttpMethod.GET, "/v1/orders", TestTokens.token("customer", "order-admin", subject = staff.toString())).andExpect(status().isOk)
        verify(getOrders).page(20, null, Caller(staff, orderAdmin = true))
        listOf(TestTokens.token(), TestTokens.token("catalog-admin"), TestTokens.token("customer", subject = "not-a-uuid")).forEach {
            call(HttpMethod.GET, "/v1/orders", it).andExpect(status().isForbidden)
                .andExpect(jsonPath("$.type").value("https://commerceflow.dev/problems/forbidden"))
        }
    }

    @Test
    fun `unknown paths are refused`() {
        call(HttpMethod.GET, "/v1/other").andExpect(status().isUnauthorized)
        call(HttpMethod.DELETE, "/v1/orders", TestTokens.token("order-admin")).andExpect(status().isForbidden)
        call(HttpMethod.GET, "/actuator/env", TestTokens.token("order-admin")).andExpect(status().isForbidden)
    }

    /** Every way a token can be wrong, on the protected operation. */
    @TestFactory
    fun `bad tokens are 401`(): List<DynamicTest> = mapOf(
        "none" to null,
        "garbage" to "abc.def.ghi",
        "expired" to TestTokens.token("order-admin", expiresAt = Instant.now().minusSeconds(300)),
        "without expiry" to TestTokens.token("order-admin", expiresAt = null),
        "for another service" to TestTokens.token("order-admin", audience = "other-service"),
        "from another issuer" to TestTokens.token("order-admin", issuer = "http://evil.test/realms/commerceflow"),
        "signed with another key" to TestTokens.token("order-admin", forged = true),
        "HS256 with the public key" to TestTokens.hmacToken("order-admin"),
    ).map { (name, token) ->
        dynamicTest(name) {
            call(HttpMethod.GET, "/v1/orders", token, null)
                .andExpect(status().isUnauthorized)
                .andExpect(header().exists("WWW-Authenticate"))
                .andExpect(content().contentTypeCompatibleWith(MediaType.APPLICATION_PROBLEM_JSON))
                .andExpect(jsonPath("$.type").value("https://commerceflow.dev/problems/unauthenticated"))
                .andExpect(jsonPath("$.correlationId").isNotEmpty)
        }
    }
}

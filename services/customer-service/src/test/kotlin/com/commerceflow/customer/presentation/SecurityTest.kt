package com.commerceflow.customer.presentation

import com.commerceflow.customer.application.Caller
import com.commerceflow.customer.application.Customers
import com.commerceflow.customer.application.NotRegistered
import com.commerceflow.customer.infrastructure.config.SecurityConfig
import com.commerceflow.customer.support.TestTokens
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.DynamicTest
import org.junit.jupiter.api.DynamicTest.dynamicTest
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.TestFactory
import org.mockito.ArgumentMatchers
import org.mockito.Mockito
import org.springframework.beans.factory.annotation.Autowired
import org.springframework.boot.webmvc.test.autoconfigure.WebMvcTest
import org.springframework.context.annotation.Import
import org.springframework.http.HttpMethod
import org.springframework.http.MediaType
import org.springframework.test.context.DynamicPropertyRegistry
import org.springframework.test.context.DynamicPropertySource
import org.springframework.test.context.bean.override.mockito.MockitoBean
import org.springframework.test.web.servlet.MockMvc
import org.springframework.test.web.servlet.request.MockMvcRequestBuilders.request
import org.springframework.test.web.servlet.result.MockMvcResultMatchers.content
import org.springframework.test.web.servlet.result.MockMvcResultMatchers.header
import org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath
import org.springframework.test.web.servlet.result.MockMvcResultMatchers.status
import java.time.Instant
import java.util.UUID

/** Who may call what (no Docker): real filter chain and token validation against a test JWKS. */
@WebMvcTest
@Import(SecurityConfig::class)
class SecurityTest {

    companion object {
        @JvmStatic
        @DynamicPropertySource
        fun auth(registry: DynamicPropertyRegistry) = TestTokens.register(registry)

        private val OPERATIONS = listOf(
            HttpMethod.POST to "/v1/customers/me", HttpMethod.GET to "/v1/customers/me", HttpMethod.PUT to "/v1/customers/me",
            HttpMethod.POST to "/v1/customers/me/addresses", HttpMethod.PUT to "/v1/customers/me/addresses/${UUID.randomUUID()}",
            HttpMethod.DELETE to "/v1/customers/me/addresses/${UUID.randomUUID()}",
        )
    }

    @Autowired lateinit var mvc: MockMvc
    @MockitoBean lateinit var customers: Customers

    @BeforeEach
    fun nobodyIsRegistered() {
        val anyone = ArgumentMatchers.any(Caller::class.java) ?: Caller(UUID.randomUUID(), null, Instant.EPOCH)
        Mockito.`when`(customers.profile(anyone)).thenThrow(NotRegistered())
    }

    private fun call(method: HttpMethod, path: String, token: String?) = mvc.perform(
        request(method, path).contentType(MediaType.APPLICATION_JSON).content("{}").apply { token?.let { header("Authorization", "Bearer $it") } },
    )

    @Test
    fun `every operation needs the role customer`() {
        OPERATIONS.forEach { (method, path) ->
            call(method, path, null).andExpect(status().isUnauthorized)
            listOf(TestTokens.token(), TestTokens.token("order-admin", "catalog-admin")).forEach {
                call(method, path, it).andExpect(status().isForbidden).andExpect(jsonPath("$.type").value("https://commerceflow.dev/problems/forbidden"))
            }
        }
        call(HttpMethod.GET, "/v1/customers/me", TestTokens.token("customer")).andExpect(status().isNotFound) // passed security
    }

    @Test
    fun `other customers cannot be named`() {
        val token = TestTokens.token("customer")
        call(HttpMethod.GET, "/v1/customers", token).andExpect(status().isForbidden)
        call(HttpMethod.GET, "/v1/customers/${UUID.randomUUID()}", token).andExpect(status().isForbidden)
        call(HttpMethod.GET, "/actuator/env", token).andExpect(status().isForbidden)
    }

    @Test
    fun `a subject that is no customer id is refused`() {
        call(HttpMethod.GET, "/v1/customers/me", TestTokens.token("customer", subject = "service-account")).andExpect(status().isForbidden)
    }

    /** Every way a token can be wrong. */
    @TestFactory
    fun `bad tokens are 401`(): List<DynamicTest> = mapOf(
        "garbage" to "abc.def.ghi",
        "expired" to TestTokens.token("customer", expiresAt = Instant.now().minusSeconds(300)),
        "without expiry" to TestTokens.token("customer", expiresAt = null),
        "for another service" to TestTokens.token("customer", audience = "other-service"),
        "from another issuer" to TestTokens.token("customer", issuer = "http://evil.test/realms/commerceflow"),
        "signed with another key" to TestTokens.token("customer", forged = true),
        "HS256 with the public key" to TestTokens.hmacToken("customer"),
    ).map { (name, token) ->
        dynamicTest(name) {
            call(HttpMethod.GET, "/v1/customers/me", token).andExpect(status().isUnauthorized).andExpect(header().exists("WWW-Authenticate"))
                .andExpect(content().contentTypeCompatibleWith(MediaType.APPLICATION_PROBLEM_JSON))
        }
    }
}

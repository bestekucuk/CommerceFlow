package com.commerceflow.pricing.presentation

import com.commerceflow.pricing.application.CreateQuote
import com.commerceflow.pricing.application.GetPrices
import com.commerceflow.pricing.application.GetQuote
import com.commerceflow.pricing.application.SetPrice
import com.commerceflow.pricing.infrastructure.config.SecurityConfig
import com.commerceflow.pricing.support.TestTokens
import org.junit.jupiter.api.DynamicTest
import org.junit.jupiter.api.DynamicTest.dynamicTest
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.TestFactory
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
    @MockitoBean lateinit var createQuote: CreateQuote
    @MockitoBean lateinit var getPrices: GetPrices
    @MockitoBean lateinit var getQuote: GetQuote
    @MockitoBean lateinit var setPrice: SetPrice
    @MockitoBean lateinit var clock: java.time.Clock

    private fun call(method: HttpMethod, path: String, token: String? = null, body: String? = null) = mvc.perform(
        request(method, path).apply {
            token?.let { header("Authorization", "Bearer $it") }
            body?.let { contentType(MediaType.APPLICATION_JSON).content(it) }
        },
    )

    @Test
    fun `only pricing-admin may write`() {
        // 400 = the request passed security and reached the controller
        call(HttpMethod.PUT, "/v1/prices/SHOE-42", TestTokens.token("pricing-admin"), "{}").andExpect(status().isBadRequest)
        listOf(TestTokens.token(), TestTokens.token("customer"), TestTokens.token("catalog-admin")).forEach {
            call(HttpMethod.PUT, "/v1/prices/SHOE-42", it, "{}").andExpect(status().isForbidden)
                .andExpect(content().contentTypeCompatibleWith(MediaType.APPLICATION_PROBLEM_JSON))
                .andExpect(jsonPath("$.type").value("https://commerceflow.dev/problems/forbidden"))
        }
    }

    @Test
    fun `reading is public, but never with a bad token`() {
        call(HttpMethod.GET, "/v1/prices/SHOE-42").andExpect(status().isNotFound)
        call(HttpMethod.GET, "/v1/prices?sku=SHOE-42").andExpect(status().isOk)
        call(HttpMethod.GET, "/v1/quotes/${UUID.randomUUID()}").andExpect(status().isNotFound)
        call(HttpMethod.POST, "/v1/quotes", body = "{}").andExpect(status().isBadRequest)
        call(HttpMethod.GET, "/v1/prices/SHOE-42", TestTokens.token(forged = true)).andExpect(status().isUnauthorized)
    }

    @Test
    fun `unknown paths are refused`() {
        call(HttpMethod.GET, "/v1/other").andExpect(status().isUnauthorized)
        call(HttpMethod.DELETE, "/v1/prices/SHOE-42", TestTokens.token("pricing-admin")).andExpect(status().isForbidden)
        call(HttpMethod.GET, "/actuator/env", TestTokens.token("pricing-admin")).andExpect(status().isForbidden)
    }

    /** Every way a token can be wrong, on the protected operation. */
    @TestFactory
    fun `bad tokens are 401`(): List<DynamicTest> = mapOf(
        "none" to null,
        "garbage" to "abc.def.ghi",
        "expired" to TestTokens.token("pricing-admin", expiresAt = Instant.now().minusSeconds(300)),
        "without expiry" to TestTokens.token("pricing-admin", expiresAt = null),
        "for another service" to TestTokens.token("pricing-admin", audience = "other-service"),
        "from another issuer" to TestTokens.token("pricing-admin", issuer = "http://evil.test/realms/commerceflow"),
        "signed with another key" to TestTokens.token("pricing-admin", forged = true),
        "HS256 with the public key" to TestTokens.hmacToken("pricing-admin"),
    ).map { (name, token) ->
        dynamicTest(name) {
            call(HttpMethod.PUT, "/v1/prices/SHOE-42", token, "{}")
                .andExpect(status().isUnauthorized)
                .andExpect(header().exists("WWW-Authenticate"))
                .andExpect(content().contentTypeCompatibleWith(MediaType.APPLICATION_PROBLEM_JSON))
                .andExpect(jsonPath("$.type").value("https://commerceflow.dev/problems/unauthenticated"))
                .andExpect(jsonPath("$.correlationId").isNotEmpty)
        }
    }
}

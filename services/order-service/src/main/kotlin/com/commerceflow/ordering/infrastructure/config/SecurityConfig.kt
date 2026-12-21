package com.commerceflow.ordering.infrastructure.config

import com.commerceflow.ordering.presentation.CorrelationIdFilter
import tools.jackson.databind.ObjectMapper
import com.nimbusds.jose.JWSAlgorithm
import com.nimbusds.jose.jwk.source.JWKSourceBuilder
import com.nimbusds.jose.proc.JWSVerificationKeySelector
import com.nimbusds.jose.proc.SecurityContext
import com.nimbusds.jose.util.DefaultResourceRetriever
import com.nimbusds.jwt.proc.DefaultJWTProcessor
import jakarta.servlet.DispatcherType
import jakarta.servlet.http.HttpServletRequest
import jakarta.servlet.http.HttpServletResponse
import org.slf4j.LoggerFactory
import org.springframework.beans.factory.annotation.Value
import org.springframework.context.annotation.Bean
import org.springframework.context.annotation.Configuration
import org.springframework.http.HttpHeaders
import org.springframework.http.HttpMethod
import org.springframework.http.HttpStatus
import org.springframework.http.MediaType
import org.springframework.http.ProblemDetail
import org.springframework.security.access.AccessDeniedException
import org.springframework.security.config.annotation.web.builders.HttpSecurity
import org.springframework.security.config.http.SessionCreationPolicy
import org.springframework.security.core.AuthenticationException
import org.springframework.security.core.authority.SimpleGrantedAuthority
import org.springframework.security.oauth2.core.DelegatingOAuth2TokenValidator
import org.springframework.security.oauth2.jwt.BadJwtException
import org.springframework.security.oauth2.jwt.JwtClaimValidator
import org.springframework.security.oauth2.jwt.JwtDecoder
import org.springframework.security.oauth2.jwt.JwtException
import org.springframework.security.oauth2.jwt.JwtValidators
import org.springframework.security.oauth2.jwt.NimbusJwtDecoder
import org.springframework.security.oauth2.server.resource.InvalidBearerTokenException
import org.springframework.security.oauth2.server.resource.authentication.JwtAuthenticationConverter
import org.springframework.security.web.AuthenticationEntryPoint
import org.springframework.security.web.SecurityFilterChain
import org.springframework.security.web.access.AccessDeniedHandler
import java.net.URI

/**
 * JWT resource server (CF-068, ADR-0015). This service validates every token itself: RS256
 * signature (JWKS), issuer, audience `order-service`, expiry. Anything not listed here is refused.
 * A request WITH an invalid token is always 401, also on public operations.
 */
@Configuration
class SecurityConfig {

    @Bean
    fun securityFilterChain(http: HttpSecurity, json: ObjectMapper): SecurityFilterChain {
        val problems = SecurityProblems(json)
        return http
            .csrf { it.disable() } // bearer tokens only: no cookies, no sessions
            .logout { it.disable() }
            .sessionManagement { it.sessionCreationPolicy(SessionCreationPolicy.STATELESS) }
            .authorizeHttpRequests {
                it.dispatcherTypeMatchers(DispatcherType.ERROR).permitAll()
                it.requestMatchers(HttpMethod.GET, "/actuator/health/**", "/actuator/info", "/actuator/prometheus").permitAll()
                // guests may order; reading one order is decided per order in GetOrders
                it.requestMatchers(HttpMethod.POST, "/v1/orders").permitAll()
                it.requestMatchers(HttpMethod.GET, "/v1/orders/{id}").permitAll()
                // cancelling is decided per order in CancelOrder: guest orders by id, others owner and order-admin
                it.requestMatchers(HttpMethod.POST, "/v1/orders/{id}/cancellation").permitAll()
                it.requestMatchers(HttpMethod.GET, "/v1/orders").hasAnyRole("customer", "order-admin")
                it.anyRequest().denyAll()
            }
            .oauth2ResourceServer { rs ->
                rs.authenticationEntryPoint(problems).accessDeniedHandler(problems)
                rs.jwt { it.jwtAuthenticationConverter(realmRoles()) }
            }
            .exceptionHandling { it.authenticationEntryPoint(problems).accessDeniedHandler(problems) }
            .build()
    }

    @Bean
    fun jwtDecoder(@Value("\${commerceflow.auth.issuer}") issuer: String, @Value("\${commerceflow.auth.jwks-url}") jwksUrl: String): JwtDecoder {
        // Keys are fetched on first use and cached, so the service starts without the identity
        // provider. Unknown key ids refetch them, rate limited: made-up ids cannot flood it.
        val keys = JWKSourceBuilder.create<SecurityContext>(URI(jwksUrl).toURL(), DefaultResourceRetriever(2_000, 3_000))
            .rateLimited(10_000).build()
        val nimbus = NimbusJwtDecoder(
            DefaultJWTProcessor<SecurityContext>().apply {
                jwsKeySelector = JWSVerificationKeySelector(JWSAlgorithm.RS256, keys)
                setJWTClaimsSetVerifier { _, _ -> } // claims are checked by the validators below
            },
        )
        nimbus.setJwtValidator(
            DelegatingOAuth2TokenValidator(
                JwtValidators.createDefaultWithIssuer(issuer),
                JwtClaimValidator<Collection<String>?>("aud") { it != null && AUDIENCE in it },
                JwtClaimValidator<Any?>("exp") { it != null },
            ),
        )
        return JwtDecoder { token ->
            try {
                nimbus.decode(token)
            } catch (e: BadJwtException) {
                throw e
            } catch (e: JwtException) {
                log.warn("token not verifiable, refusing it: {}", e.message) // e.g. JWKS unreachable: fail closed
                throw BadJwtException("The token cannot be verified", e)
            }
        }
    }

    /** Keycloak realm roles: `realm_access.roles: [x]` becomes the authority ROLE_x. */
    private fun realmRoles() = JwtAuthenticationConverter().apply {
        setJwtGrantedAuthoritiesConverter { jwt ->
            val roles = (jwt.claims["realm_access"] as? Map<*, *>)?.get("roles") as? Collection<*>
            roles.orEmpty().map { SimpleGrantedAuthority("ROLE_$it") }
        }
    }

    companion object {
        const val AUDIENCE = "order-service"
        private val log = LoggerFactory.getLogger(SecurityConfig::class.java)
    }
}

/** 401 and 403 as RFC 9457 problem details, without saying why a token was refused. */
class SecurityProblems(private val json: ObjectMapper) : AuthenticationEntryPoint, AccessDeniedHandler {

    override fun commence(request: HttpServletRequest, response: HttpServletResponse, e: AuthenticationException) {
        response.setHeader(HttpHeaders.WWW_AUTHENTICATE, if (e is InvalidBearerTokenException) "Bearer error=\"invalid_token\"" else "Bearer")
        write(HttpStatus.UNAUTHORIZED, "unauthenticated", "Sign-in required", "Send a valid access token", request, response)
    }

    override fun handle(request: HttpServletRequest, response: HttpServletResponse, e: AccessDeniedException) =
        write(HttpStatus.FORBIDDEN, "forbidden", "Not allowed", "Your account does not have the role for this operation", request, response)

    private fun write(status: HttpStatus, type: String, title: String, detail: String, request: HttpServletRequest, response: HttpServletResponse) {
        val problem = ProblemDetail.forStatus(status).apply {
            this.type = URI.create("https://commerceflow.dev/problems/$type")
            this.title = title
            this.detail = detail
            setProperty("correlationId", CorrelationIdFilter.current(request))
        }
        response.status = status.value()
        response.contentType = MediaType.APPLICATION_PROBLEM_JSON_VALUE
        json.writeValue(response.outputStream, problem)
    }
}

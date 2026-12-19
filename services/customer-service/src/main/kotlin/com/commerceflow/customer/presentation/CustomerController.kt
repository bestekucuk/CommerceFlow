package com.commerceflow.customer.presentation

import com.commerceflow.customer.application.Caller
import com.commerceflow.customer.application.Customers
import com.commerceflow.customer.domain.Customer
import com.commerceflow.customer.domain.PostalAddress
import com.commerceflow.customer.domain.SavedAddress
import jakarta.servlet.http.HttpServletRequest
import org.slf4j.LoggerFactory
import org.springframework.http.CacheControl
import org.springframework.http.HttpStatus
import org.springframework.http.ResponseEntity
import org.springframework.security.core.annotation.AuthenticationPrincipal
import org.springframework.security.oauth2.jwt.Jwt
import org.springframework.web.bind.annotation.DeleteMapping
import org.springframework.web.bind.annotation.GetMapping
import org.springframework.web.bind.annotation.PathVariable
import org.springframework.web.bind.annotation.PostMapping
import org.springframework.web.bind.annotation.PutMapping
import org.springframework.web.bind.annotation.RequestBody
import org.springframework.web.bind.annotation.RequestMapping
import org.springframework.web.bind.annotation.RestController
import java.net.URI
import java.time.Instant
import java.util.UUID

class InvalidRequest(message: String) : RuntimeException(message)

data class ProfileRequest(val fullName: String?, val phone: String?)

data class AddressRequest(
    val name: String?, val line1: String?, val line2: String?, val city: String?, val postalCode: String?, val country: String?, val isDefault: Boolean?,
) {
    fun toPostal() = PostalAddress(
        required("name", name), required("line1", line1), line2.orNull(), required("city", city), required("postalCode", postalCode), required("country", country),
    )

    private fun required(field: String, value: String?) = value.orNull() ?: throw InvalidRequest("$field is required")
}

data class AddressResponse(
    val id: UUID, val name: String, val line1: String, val line2: String?, val city: String, val postalCode: String, val country: String, val isDefault: Boolean,
) {
    companion object {
        fun of(a: SavedAddress) = with(a.postal) { AddressResponse(a.id, name, line1, line2, city, postalCode, country, a.isDefault) }
    }
}

data class CustomerResponse(
    val id: UUID, val email: String, val fullName: String?, val phone: String?, val addresses: List<AddressResponse>, val createdAt: Instant,
) {
    companion object {
        fun of(c: Customer) = CustomerResponse(c.id, c.email, c.fullName, c.phone, c.addresses.map(AddressResponse::of), c.createdAt)
    }
}

/**
 * The signed-in customer's own record (contracts/openapi/customer-service.v1.yaml). Access rules:
 * SecurityConfig. Personal data: responses are not cached and nothing but ids is logged.
 */
@RestController
@RequestMapping("/v1/customers/me")
class CustomerController(private val customers: Customers) {
    private val log = LoggerFactory.getLogger(javaClass)

    @PostMapping
    fun register(@AuthenticationPrincipal token: Jwt, request: HttpServletRequest): ResponseEntity<CustomerResponse> {
        val result = customers.register(token.caller(), CorrelationIdFilter.current(request))
        if (result.created) log.info("customer registered customerId={}", result.customer.id)
        return respond(if (result.created) HttpStatus.CREATED else HttpStatus.OK, CustomerResponse.of(result.customer))
    }

    @GetMapping
    fun profile(@AuthenticationPrincipal token: Jwt) = respond(HttpStatus.OK, CustomerResponse.of(customers.profile(token.caller())))

    @PutMapping
    fun update(@AuthenticationPrincipal token: Jwt, @RequestBody body: ProfileRequest) =
        respond(HttpStatus.OK, CustomerResponse.of(customers.updateProfile(token.caller(), body.fullName.orNull(), body.phone.orNull())))

    @PostMapping("/addresses")
    fun addAddress(@AuthenticationPrincipal token: Jwt, @RequestBody body: AddressRequest): ResponseEntity<AddressResponse> {
        val added = customers.addAddress(token.caller(), body.toPostal(), body.isDefault == true)
        return ResponseEntity.created(URI.create("/v1/customers/me/addresses/${added.id}")).cacheControl(CacheControl.noStore()).body(AddressResponse.of(added))
    }

    @PutMapping("/addresses/{id}")
    fun replaceAddress(@AuthenticationPrincipal token: Jwt, @PathVariable id: UUID, @RequestBody body: AddressRequest) =
        respond(HttpStatus.OK, AddressResponse.of(customers.replaceAddress(token.caller(), id, body.toPostal(), body.isDefault == true)))

    @DeleteMapping("/addresses/{id}")
    fun removeAddress(@AuthenticationPrincipal token: Jwt, @PathVariable id: UUID): ResponseEntity<Void> {
        customers.removeAddress(token.caller(), id)
        return ResponseEntity.noContent().build()
    }

    private fun <T : Any> respond(status: HttpStatus, body: T): ResponseEntity<T> = ResponseEntity.status(status).cacheControl(CacheControl.noStore()).body(body)
}

/** Keycloak subjects are UUIDs; a token without a usable subject identifies nobody. */
private fun Jwt.caller(): Caller {
    val id = runCatching { UUID.fromString(subject) }.getOrNull()
    return Caller(id ?: throw UnknownCaller(), getClaimAsString("email"), issuedAt ?: throw UnknownCaller())
}

class UnknownCaller : RuntimeException("The token does not identify a customer")

private fun String?.orNull(): String? = this?.trim()?.ifEmpty { null }

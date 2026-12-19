package com.commerceflow.customer.presentation

import com.commerceflow.customer.application.EmailMissing
import com.commerceflow.customer.application.NotRegistered
import com.commerceflow.customer.domain.AddressNotFound
import com.commerceflow.customer.domain.InvalidCustomer
import jakarta.servlet.http.HttpServletRequest
import org.springframework.core.Ordered
import org.springframework.core.annotation.Order
import org.springframework.http.HttpStatus
import org.springframework.http.ProblemDetail
import org.springframework.http.converter.HttpMessageNotReadableException
import org.springframework.web.bind.annotation.ExceptionHandler
import org.springframework.web.bind.annotation.RestControllerAdvice
import org.springframework.web.method.annotation.MethodArgumentTypeMismatchException
import java.net.URI

/**
 * RFC 9457 problem details. They never repeat what was sent: it may be personal data. Goes before
 * Spring Boot's own handler, whose texts do.
 */
@Order(Ordered.HIGHEST_PRECEDENCE)
@RestControllerAdvice
class ProblemHandler {

    @ExceptionHandler(InvalidRequest::class)
    fun invalid(e: InvalidRequest, request: HttpServletRequest) = problem(HttpStatus.BAD_REQUEST, "invalid-request", "Invalid request", e.message, request)

    @ExceptionHandler(HttpMessageNotReadableException::class, MethodArgumentTypeMismatchException::class)
    fun malformed(request: HttpServletRequest) =
        problem(HttpStatus.BAD_REQUEST, "invalid-request", "Invalid request", "Malformed request body or parameter", request)

    @ExceptionHandler(BodyTooLarge::class)
    fun tooLarge(e: BodyTooLarge, request: HttpServletRequest) =
        problem(HttpStatus.CONTENT_TOO_LARGE, "too-large", "Request too large", e.message, request)

    @ExceptionHandler(InvalidCustomer::class)
    fun rule(e: InvalidCustomer, request: HttpServletRequest) =
        problem(HttpStatus.UNPROCESSABLE_CONTENT, "invalid-customer", "Customer rule violated", e.message, request)

    @ExceptionHandler(EmailMissing::class)
    fun emailMissing(e: EmailMissing, request: HttpServletRequest) =
        problem(HttpStatus.UNPROCESSABLE_CONTENT, "email-missing", "E-mail required", e.message, request)

    @ExceptionHandler(NotRegistered::class)
    fun notRegistered(request: HttpServletRequest) =
        problem(HttpStatus.NOT_FOUND, "not-registered", "Customer not registered", "POST /v1/customers/me first", request)

    @ExceptionHandler(AddressNotFound::class)
    fun addressNotFound(request: HttpServletRequest) = problem(HttpStatus.NOT_FOUND, "not-found", "Address not found", null, request)

    @ExceptionHandler(UnknownCaller::class)
    fun unknownCaller(e: UnknownCaller, request: HttpServletRequest) = problem(HttpStatus.FORBIDDEN, "forbidden", "Not allowed", e.message, request)

    private fun problem(status: HttpStatus, type: String, title: String, detail: String?, request: HttpServletRequest) =
        ProblemDetail.forStatus(status).apply {
            this.type = URI.create("https://commerceflow.dev/problems/$type")
            this.title = title
            this.detail = detail
            setProperty("correlationId", CorrelationIdFilter.current(request))
        }
}

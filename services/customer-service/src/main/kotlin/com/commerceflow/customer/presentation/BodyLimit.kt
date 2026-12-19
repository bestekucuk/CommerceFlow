package com.commerceflow.customer.presentation

import org.springframework.core.MethodParameter
import org.springframework.http.HttpInputMessage
import org.springframework.http.converter.HttpMessageConverter
import org.springframework.web.bind.annotation.RestControllerAdvice
import org.springframework.web.servlet.mvc.method.annotation.RequestBodyAdviceAdapter
import java.io.ByteArrayInputStream
import java.lang.reflect.Type

class BodyTooLarge : RuntimeException("The request body may have at most ${BodyLimit.MAX_BYTES} bytes")

/** Counts what is really read, so it also holds for chunked requests without a Content-Length. */
@RestControllerAdvice
class BodyLimit : RequestBodyAdviceAdapter() {

    override fun supports(parameter: MethodParameter, target: Type, converter: Class<out HttpMessageConverter<*>>) = true

    override fun beforeBodyRead(input: HttpInputMessage, parameter: MethodParameter, target: Type, converter: Class<out HttpMessageConverter<*>>): HttpInputMessage {
        val body = input.body.readNBytes(MAX_BYTES + 1)
        if (body.size > MAX_BYTES) throw BodyTooLarge()
        return object : HttpInputMessage {
            override fun getBody() = ByteArrayInputStream(body)
            override fun getHeaders() = input.headers
        }
    }

    companion object {
        const val MAX_BYTES = 16 * 1024
    }
}

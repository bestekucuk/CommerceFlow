package com.commerceflow.customer.infrastructure.persistence

import com.commerceflow.customer.application.CustomerRepository
import com.commerceflow.customer.domain.Customer
import com.commerceflow.customer.domain.PostalAddress
import com.commerceflow.customer.domain.SavedAddress
import org.springframework.jdbc.core.simple.JdbcClient
import java.sql.Timestamp
import java.util.UUID

class JdbcCustomerRepository(private val jdbc: JdbcClient) : CustomerRepository {

    override fun insert(customer: Customer): Boolean = jdbc.sql(
        """
        INSERT INTO customer (id, email, email_as_of, full_name, phone, created_at)
        VALUES (:id, :email, :asOf, :fullName, :phone, :createdAt) ON CONFLICT (id) DO NOTHING
        """,
    ).profile(customer).param("createdAt", Timestamp.from(customer.createdAt)).update() == 1

    override fun find(id: UUID): Customer? = read(id, "")

    override fun lock(id: UUID): Customer? = read(id, "FOR UPDATE")

    private fun read(id: UUID, locking: String): Customer? =
        jdbc.sql("SELECT id, email, email_as_of, full_name, phone, created_at FROM customer WHERE id = :id $locking")
            .param("id", id)
            .query { rs, _ ->
                Customer(
                    id = rs.getObject("id", UUID::class.java), email = rs.getString("email"),
                    emailAsOf = rs.getTimestamp("email_as_of").toInstant(), fullName = rs.getString("full_name"),
                    phone = rs.getString("phone"), addresses = emptyList(), createdAt = rs.getTimestamp("created_at").toInstant(),
                )
            }
            .optional().orElse(null)
            ?.copy(addresses = addresses(id))

    private fun addresses(customerId: UUID): List<SavedAddress> = jdbc.sql(
        "SELECT id, is_default, name, line1, line2, city, postal_code, country FROM address WHERE customer_id = :id ORDER BY position",
    ).param("id", customerId).query { rs, _ ->
        SavedAddress(
            rs.getObject("id", UUID::class.java),
            PostalAddress(rs.getString("name"), rs.getString("line1"), rs.getString("line2"), rs.getString("city"), rs.getString("postal_code"), rs.getString("country")),
            rs.getBoolean("is_default"),
        )
    }.list()

    override fun saveProfile(customer: Customer) {
        jdbc.sql("UPDATE customer SET email = :email, email_as_of = :asOf, full_name = :fullName, phone = :phone WHERE id = :id")
            .profile(customer).update()
    }

    /** The address book is short, so it is written anew instead of compared row by row. */
    override fun saveAddresses(customer: Customer) {
        jdbc.sql("DELETE FROM address WHERE customer_id = :id").param("id", customer.id).update()
        customer.addresses.forEachIndexed { position, a ->
            jdbc.sql(
                """
                INSERT INTO address (id, customer_id, position, is_default, name, line1, line2, city, postal_code, country)
                VALUES (:id, :customerId, :position, :isDefault, :name, :line1, :line2, :city, :postalCode, :country)
                """,
            ).param("id", a.id).param("customerId", customer.id).param("position", position).param("isDefault", a.isDefault)
                .param("name", a.postal.name).param("line1", a.postal.line1).param("line2", a.postal.line2).param("city", a.postal.city)
                .param("postalCode", a.postal.postalCode).param("country", a.postal.country).update()
        }
    }

    private fun JdbcClient.StatementSpec.profile(c: Customer) =
        param("id", c.id).param("email", c.email).param("asOf", Timestamp.from(c.emailAsOf)).param("fullName", c.fullName).param("phone", c.phone)
}

# 0017. Order mail is sent at least once, from the notification table

- Status: Proposed (acceptance by the project owner to be recorded here)
- Date: 2026-12-23
- Deciders: project owner, commerce-architect
- Affected areas: `services/notification-service`, `infrastructure/`

## Context

CF-063 sends e-mail for the order lifecycle. SMTP cannot take part in a database transaction, so "exactly
one mail" cannot be guaranteed end to end. Signed-in customers' addresses arrive in customer events. A
guest's address exists only in `order_db`: by rule it never enters an event.

## Decision

1. Each event creates at most one notification per channel (inbox plus a unique key). Consuming never
   talks to SMTP.
2. **Sending is at-least-once.** After a crash between SMTP acceptance and the database update, the mail
   is sent again with the same `Message-ID`.
3. Retries run from the notification table with a lease and backoff, not from Kafka retry topics.
4. The recipient is looked up when the mail is sent; the notification row stores no address.
5. Events from before the service was activated, or older than 72 hours, send no mail.
6. Mails contain neither a link to the order nor its full id: the id of a guest order grants access
   (ADR-0016).
7. **Guests get no mail for now.** The rule that keeps their address out of events stays in force. The
   owner was asked and gave no explicit answer; this is the default that changes no rule.

## Alternatives considered

- **Mark as sent before sending:** no repeats, but mails are lost silently.
- **Kafka retry topics:** more topics, and still no final state or attempt count to look at.
- **Guest address in its own event** on a separate, short-lived topic read only by notification-service:
  the preferred way if guests are to get mail. It can be added without changing what exists, but needs the
  owner's decision, because the address then leaves order-service.
- **Guest address as a field of `OrderCreated`:** smaller, but every reader of order events gets it, for 14 days.
- **Reading the address from order-service over HTTP:** runtime coupling, and the response also contains
  the delivery address.

## Consequences

- In rare cases a buyer receives the same mail twice.
- An SMTP outage delays mail but never blocks consuming or an order.
- A guest order ends as `NO_RECIPIENT`, which is counted and is not an error.
- Before a real mail provider: verified e-mail addresses and rate limits (CF-024), SMTP login, and a longer
  wait after the message body.

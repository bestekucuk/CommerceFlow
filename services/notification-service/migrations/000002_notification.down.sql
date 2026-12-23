-- Local development only; production rolls forward.
-- The inbox rows go too: otherwise a reread of the topics would count every event as a
-- duplicate and leave the recreated projections empty.
DELETE FROM inbox WHERE consumer = 'notification-service';
DROP TABLE IF EXISTS notification;
DROP TABLE IF EXISTS order_ref;
DROP TABLE IF EXISTS customer_contact;
DROP TABLE IF EXISTS activation;

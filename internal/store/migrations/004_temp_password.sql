-- Set when an administrator gave the user a temporary password: the user must replace it
-- before doing anything else, and it stops working at this time (unix seconds).
ALTER TABLE users ADD COLUMN password_temp_until INTEGER;

-- Retention (T9.1 remediation): pending sign-in codes no longer store
-- the address they were sent to. The verify request already carries
-- the address (its canonical form derives the account id the pending
-- row is checked against), and expired rows are swept opportunistically
-- on start, so keeping a copy of the address in email_codes only
-- extended how long it lived at rest.
ALTER TABLE email_codes DROP COLUMN email;

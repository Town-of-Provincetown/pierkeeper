DROP TRIGGER IF EXISTS identity_emails_admin_requires_email ON identity_emails;
DROP FUNCTION IF EXISTS prevent_removing_last_admin_email();
DROP TRIGGER IF EXISTS users_admin_requires_email ON users;
DROP FUNCTION IF EXISTS enforce_admin_requires_email();
DROP TABLE IF EXISTS organization_town_records;
DROP TABLE IF EXISTS organizations;

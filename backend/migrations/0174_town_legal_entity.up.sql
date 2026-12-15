-- The Town of Provincetown owns PierKeeper.
-- Replace the former operator name when it is still the legal entity.
-- A name the town already saved stays as it is.
UPDATE compliance_program
SET legal_entity = 'Town of Provincetown'
WHERE legal_entity = 'Menantic Aviation LLC';

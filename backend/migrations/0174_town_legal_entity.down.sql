-- Put the former operator name back when the legal entity is still the town name.
UPDATE compliance_program
SET legal_entity = 'Menantic Aviation LLC'
WHERE legal_entity = 'Town of Provincetown';

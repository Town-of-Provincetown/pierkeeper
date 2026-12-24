-- Reverse 0183: remove the two new fields. The numbers that vessels hold stay in field_values.
-- The state registration and the hull ID stay on each type, and the registration is required
-- again on the three built-in types that required it.
DELETE FROM vessel_type_fields WHERE built_in AND field_key IN ('documentation_number', 'serial_number');
UPDATE vessel_type_fields SET label = 'Registration #' WHERE built_in AND field_key = 'registration_number';
UPDATE vessel_type_fields f SET requirement = 'required_to_submit'
FROM vessel_types vt
WHERE vt.id = f.vessel_type_id AND vt.built_in AND vt.slug IN ('powerboat', 'pwc', 'commercial')
  AND f.built_in AND f.field_key = 'registration_number';
UPDATE vessel_type_fields f SET position = o.place
FROM (SELECT id, row_number() OVER (PARTITION BY vessel_type_id ORDER BY position, id) - 1 AS place FROM vessel_type_fields) o
WHERE o.id = f.id;

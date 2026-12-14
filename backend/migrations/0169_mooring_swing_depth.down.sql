ALTER TABLE moorings
  DROP CONSTRAINT IF EXISTS moorings_shallowest_swing_depth_m_check,
  DROP COLUMN IF EXISTS shallowest_swing_depth_m;

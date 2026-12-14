-- Store the shallowest depth (meters below MLLW) across the mooring swing circle (issue #22).
ALTER TABLE moorings
  ADD COLUMN shallowest_swing_depth_m double precision
    CONSTRAINT moorings_shallowest_swing_depth_m_check
    CHECK (shallowest_swing_depth_m IS NULL OR shallowest_swing_depth_m >= 0);

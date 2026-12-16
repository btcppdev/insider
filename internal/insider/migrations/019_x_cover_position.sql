ALTER TABLE insider_publications ADD COLUMN x_cover_position text NOT NULL DEFAULT ''
 CHECK (x_cover_position IN ('', 'center', 'top', 'bottom', 'left', 'right'));

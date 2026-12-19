-- Only the next on-demand ISU refresh fills the names. The member purge deletes them with the list.
ALTER TABLE isu_flow_members
    ADD COLUMN full_name text,
    ADD COLUMN name_key text;

-- One aggregate verdict per audience. Existing revisions and non-sheet links have no verdict.
ALTER TABLE subject_link_revisions ADD COLUMN sheet_match jsonb;
ALTER TABLE subject_link_revisions ADD CONSTRAINT ck_subject_link_revisions_sheet_match CHECK (
    sheet_match IS NULL OR (jsonb_typeof(sheet_match) = 'array' AND visibility <> 'PRIVATE')
);

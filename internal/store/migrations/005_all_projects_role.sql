-- A role the user has in every project, including projects created later ('' = none).
-- A specific membership with a higher role still wins for that project.
ALTER TABLE users ADD COLUMN all_projects_role TEXT NOT NULL DEFAULT '';

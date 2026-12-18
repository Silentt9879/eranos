-- The app was called Tally, and named its groups table after itself. Now
-- it's Eranos, the table gets a name that isn't the app's, so it won't
-- need renaming again. Foreign keys that point to it follow the new name.
RENAME TABLE tally_groups TO expense_groups;

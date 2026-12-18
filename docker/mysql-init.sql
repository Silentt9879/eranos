-- MySQL runs this once, when its container first sets up its data. It adds
-- a second database, for the store's tests (TestMySQL): they leave their
-- data behind, which shouldn't end up in the app's own database.
CREATE DATABASE eranos_test;
GRANT ALL ON eranos_test.* TO 'eranos'@'%';

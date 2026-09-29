-- Separate database for automated tests so `task test` never touches
-- development data. Runs only when the volume is first created.
CREATE DATABASE remote_orchestrator_test;

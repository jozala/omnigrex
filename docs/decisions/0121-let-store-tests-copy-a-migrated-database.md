---
status: Accepted; amends 0037
date: 2026-12-28
decision-makers: [Mariusz]
---
# Let store tests copy a migrated database

## Context

[Decision 0037](0037-reuse-postgres-processes-with-isolated-test-databases.md) gave every store test an empty database and forbade copies of a migrated one, so that no test could hide a problem of the migrations.
Since then the suite grew to more than a thousand cases, and nearly all of them apply the same migrations before they test something else.
On one computer this took about a third of the suite's time.

## Decision

A store test may ask by name for a copy of a template database that the real migrations fill once per test binary.
An empty database stays the default.
Tests of migrations, of migration history, and of the first start of a store keep empty databases or their own PostgreSQL process.
The rest of decision 0037 stays: each test has its own database with committed data and its own connections, and durability settings stay on.

## Rationale

A copy has exactly the schema that the migrations create, so a test of store behavior sees no difference.
Only `startMigratedPostgres` and the two helpers that call it give a copy, and each says so, while a changed default would silently take coverage from migration tests.
The scenario tests already use such a template.

## Consequences

A fault that appears only when migrations run many times concurrently with other tests is left to the dedicated concurrent-migration tests.
A new test of migrations must not use a helper that copies the template.

## Links

- [Plan for faster and better tests](../plans/2026-12-28-faster-tests.md).
- [Contributor testing guide](../contributors/testing.md#investigate-test-duration).

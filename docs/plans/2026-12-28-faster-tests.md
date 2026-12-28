# Faster and better tests

Status: approved by Mariusz on 2026-12-28.

## Goal

- A Pull Request gets a green `check` in under 15 minutes from the push.
- `main` reaches `release-candidate` in under 30 minutes from the push.
- Both hold for typical runs, not only for the best one.
- No behavior loses its test, and no production behavior changes.

## Approved record

Round 1 was answered on 2026-12-28.
The questions are shortened here, and the answers are copied as given.

| Question | Recommendation | Answer of Mariusz |
| --- | --- | --- |
| Q1 Target | PR about 20 minutes from push to a green `check`; `main` under 30 minutes from push to `release-candidate`; typical runs | "Yes, but PR under 15 minutes since it is already ~34mins." |
| Q2 `development-smoke-microsandbox` stops rerunning the whole suite and checks that the published image starts in a microVM, Docker and Compose work inside it, Go modules resolve offline, caches and the Pi Session survive into a second Turn, and a small set of race and database tests pass | Yes | "Yes" |
| Q3 Deleting tests without asking | Only when another test checks the same behavior and coverage does not drop; low-value tests go on a list | "Both same behaviour already covered and low-value as long as these are confirmed by both agents reviewing the change." |
| Q4 Scenarios in memory and on PostgreSQL | Keep both, and measure what each run catches | "yes" |
| Q5 Number of jobs | At most 6 heavy jobs per run, after using the 4 CPUs of each machine; cancel outdated PR runs, never runs on `main` | "yes, but I'd prefer other improvements first that will also work without paralellizing this way" |
| Q6 Caches | Go and Docker builds, written only by `main`, read by PRs; jobs that publish or qualify a release stay uncached | "yes" |
| Q7 What waits for a decision | Production behavior, removing a check from the required gate beyond Q2, contradicting a decision record beyond Q2, repository settings, raising a time limit | "yes, but you can use KVM host for testing if useful. Just take into account I run the omnigrex installation there and do not remove/destroy it." |
| Q8 Pull Requests and merging | Open draft PRs without asking, and squash-merge when CI is green and neither reviewer has an important finding left; risky PRs stay drafts | "yes, you can open and merge PRs without asking when CI and both reviews pass" |

Round 2 was answered on 2026-12-28.

| Question | Recommendation | Answer of Mariusz |
| --- | --- | --- |
| Q9 Run the unit suite once per PR, in `development-qualification` | Yes; raise its CPU limit from 2 to 4, and keep its memory and process limits | "yes" |
| Q10 Copy a migrated database in `store` tests, which changes decision 0037 | Yes; the real migrations create the template, and tests of migrations and startup keep fresh databases | "yes, you can change decision 0037", after the explanation that the default stays an empty database and that tests ask for a migrated copy by name |
| Q11 Small production refactors for testability without asking each time | Yes, if behavior stays identical and both reviewers confirm it | "yes, you should also add to AGENTS.md instruction that waiting fixed time in the tests is a bad design and should be avoided" |

Reviews: "When there are findings in the reviews you should fix important ones and ask for another review. You should repeat that up to 8 rounds. If there is still no agreement - you should ask me."
Each change is reviewed by one Claude subagent and one OpenCode agent on GPT-6.1 Sol, started through Orca.

## Measurements

The baseline is CI on 2026-12-27 and 2026-12-28, after #377.
The profile sampled the CPU of a 4-CPU GitHub runner in every phase of the two longest jobs.

| Job | Minutes now | CPU work with all 4 CPUs busy | Average CPU use |
| --- | ---: | ---: | ---: |
| `docker-check` | 26-34 | 15.9 | 46% |
| `microsandbox` | 26-34 | 9.0 | 29% |
| `development-qualification` | 12-16 | not measured | not measured |
| `postgres-scenarios`, each half | 9-12 | not measured | not measured |
| `publish` (`main`) | 5-8 | not measured | not measured |
| `development-smoke-microsandbox` (`main`) | 39-67, failed in 4 of its last 5 finished runs | not measured | not measured |

| Experiment | Result |
| --- | --- |
| `internal/store` with 4 tests in parallel on GitHub | 159 s, against 315 s in the earlier CI run; the only failing test needed an image that the experiment had not built |
| The same with 8 and 16 | 180 s and 232 s, and three more tests fail at 16 |
| Pi Workflow and recovery cases on microVMs, 4 at once | All 25 cases pass; the job takes 7.2 minutes against 16.4 one by one |
| The same on Docker | Fails: the startup reconciler of one case removes the containers of the others, because every case has its own database |
| `internal/store` on a Mac with 4 in parallel, migrating every database or copying one migrated template | 110 s or 77 s; five tests need an empty database |
| Importing the Pi image once per run instead of twice per case | No measurable gain; dropped |
| The shorter development smoke of slice 1 on published images | Passes in 11.6 minutes with 2 CPUs and 11.2 with 4, against 39-67 before |

Other facts that the plan uses:

- 274 unit tests of seven packages run again in the integration step (51 s).
- The integration step creates 737 databases, and migrating a fresh one takes about 0.25 s.
- The browser suite uses 2 workers for 2.7 minutes at 28% CPU.
- The patched microVM agent compiles from pinned sources in every job that builds the microVM image, for 3 to 5 minutes.
- The unit suite runs in full in `docker-check` and again in `development-qualification`.

## Slices

Each slice is one Pull Request, and each records its time before and after.

1. **Development smoke on `main`.** Replace the two full suites with the checks of Q2, build the qualification image from the published runtime image, and run the smoke beside the deployment smokes. `release-candidate` still needs all of them.
2. **Store and integration tests.** Run `internal/store` with 4 tests in parallel, with its conformance subtests, copy a migrated template where a test asks for one (Q10), enforce it with a test as the scenarios do, and stop running the 274 unit tests twice. Measure the other packages before changing `-parallel 8` in `mise.toml`.
3. **Pi cases.** Run the microVM cases 4 at once. On Docker, run in parallel only the cases that no reconciler can disturb, and keep the recovery cases alone on the daemon.
4. **Slow and flaky tests.** Share one `go list` result between the dependency tests, replace fixed waits, use 4 browser workers, and fix the tests that failed without a cause in the change under test.
5. **Caches and outdated runs.** Add the caches of Q6 and cancel outdated runs of Pull Requests.
6. **`microsandbox` job.** Run its independent phases side by side within the memory and CPU of the runner.
7. **`docker-check` job.** Run phases that mostly wait beside phases that mostly compute, and apply the answer to Q9.
8. **Publication.** Build the three images in parallel.
9. **Test quality.** Compare coverage per test, and remove duplicate and low-value tests that both reviewers confirm.
10. **Close.** Measure at least 5 Pull Request runs and 3 `main` runs, update the guides and decision records, and delete the experiment branches.

A sixth job is the last resort, if the target is still missed after slice 9.

## Expected result

These are estimates from the measurements, not promises.

| Path | Now | Expected |
| --- | ---: | ---: |
| Pull Request | 31-34 min | 12-15 min |
| `main` to `release-candidate` | about 90 min or more | 25-30 min |

## Results

The work was done on 2026-12-28.

"Before" is the state right before the slice, so it already has the gains of earlier slices.
The "After" of slices 1, 6 and 7, of the browser tests and of #418 comes from runs of the final layout, and the others come from the trial of the slice.

| Slice | Pull Request | Before | After |
| --- | --- | --- | --- |
| 1 Development smoke | #391 | `development-smoke-microsandbox` 39-67 minutes, after the deployment smokes | 9-14 minutes, beside them |
| 2 Store tests | #395 | 387 s | 61-103 s; 68-230 s in the final layout, where other groups of `docker-check` use the machine too |
| 3 Pi cases on microVMs | #398 | 9 minutes | 4 minutes |
| 4 Slow and flaky tests | #393, #399, #405 | Dependency tests 46 s, health check test 21 s, browser suite 172 s | 3 s, no wait, 112 s; store tests move the time of their database instead of sleeping |
| 5 Reuse from `main` | #396 | 185 s for the microVM image, 195 s for vet and compiling | 43 s and 84 s, on Pull Requests only |
| 6 `microsandbox` | #400, #411 | 23-28 minutes | two jobs of 7-12 minutes on Pull Requests, and of 9-14 on `main` |
| 7 `docker-check` | #401, #406, #411 | 21-30 minutes | 9-14 minutes on Pull Requests, 10-19 on `main`; the UI checks run after the unit tests in `development-qualification` |
| 8 Publication | none | 400 s | 393 s in a trial, so the change was dropped |
| 9 Test quality | #404 | 24 scenario tests that others cover | removed, with about 1,750 lines |
| Later: browser tests that control the time | #417 | 591 tests in 4.3-5.0 minutes | 2.6-3.9 minutes |
| Later: `main` publishes beside the tests | #418 | 30.3-41.3 minutes to `release-candidate` | 19.2-19.7 minutes |

Five things differ from the plan or came up on the way:

- Artifacts of runs on `main` replace the caches of Q6, because GitHub does not record who saved a cache ([decision 0123](../decisions/0123-let-only-pull-requests-reuse-what-main-compiled.md)).
- The sixth job of Q5 is in use, as `microsandbox-pi` ([decision 0126](../decisions/0126-run-the-microvm-tests-on-two-machines.md)).
- Runs on `main` use up to nine large jobs at once instead of the six of Q5, which Mariusz approved with [decision 0127](../decisions/0127-publish-main-beside-the-qualifications.md).
- `docker-check` runs groups side by side, and so does `microsandbox`.
  Both changes first made tests fail that depended on a fast machine or on files of another suite; #406, #408 and #409 fixed those.
- Two rare races in Omnigrex itself showed up as failing tests.
  Their fixes change production behavior, and Mariusz approved them: #407 and #414.

### Complete runs

All times are from the push, including the wait for a free runner, and only green runs count.
Two more Pull Request runs of the final layout failed.
One failed probably because of the race that #414 fixes, the other because of a mistake in a new test of #418 and a store test that #419 fixes.

| Run | Before | Final layout | Target |
| --- | --- | --- | --- |
| Pull Request, to a green `check` | about 34 minutes | 10.8-15.8 minutes, half of them in 13.4 or less (17 green runs) | under 15 minutes |
| `main`, to `release-candidate` | 88-114 minutes (the last 5 green runs before #391) | 19.2-19.7 minutes since #418 (2 runs) | under 30 minutes |

GitHub assigns machines with different processors, and the same tests take up to 1.7 times as long on the slowest.
The browser suite of the UI is part of `development-qualification` and grows with the UI: it had 298 tests in the morning of that day and 591 in the evening.
The one Pull Request over 15 minutes waited for it, before #417 made it faster, so this job is the first to watch.

Before #418, `main` missed its target and took 30.3-41.3 minutes (10 runs).
The tests took 14-19 minutes there, and only then did `publish` and the smoke tests of the published images start, which took 16-22 minutes more.
Both parts now run at the same time, so the slower one decides: usually `publish` and then the development smoke.

### What the scenarios catch in memory and on PostgreSQL

This is the measurement of Q4.
Random faults were planted in the lines of `internal/store` that the scenarios reach, for example `=` instead of `<>` or a missing `FOR UPDATE`.
For each fault the store tests ran first, and the scenarios on PostgreSQL only when the store tests noticed nothing.

| Who noticed the fault | Faults |
| --- | --- |
| The store tests | 99 |
| Only the scenarios on PostgreSQL | 2 |
| Neither | 18 |

- The two faults are in code that no store test reaches: `openRounds` in `coordinator_needs.go`, which reads the open questions of Work Items, and `RetireCollaborationRounds` in `collaboration.go`, which closes them.
- Most of the 18 loosen a check of several conditions, such as `||` changed to `&&` in the comparison of an Agent Turn's lease.
  No test tries each condition alone.

The scenarios in memory do not use the store, so a second measurement planted faults in the other code that both runs reach, such as the coordinator and the GitHub provider.
Every fault was tried in both runs, and both noticed the same ones.

| Who noticed the fault | Faults |
| --- | --- |
| The scenarios in memory and on PostgreSQL | 24 |
| Only one of them | 0 |
| Neither | 12 |

- In this sample the scenarios on PostgreSQL showed nothing about the coordinator that the scenarios in memory did not show, and they need much more time: two CI jobs of 6-12 minutes instead of 2-4 minutes in one.
  The sample is small, so rare differences are still possible.
- Their own value is the connection between the coordinator and the store, where they caught 2 faults of 119 alone.
- Both runs stay, as decided in Q4.

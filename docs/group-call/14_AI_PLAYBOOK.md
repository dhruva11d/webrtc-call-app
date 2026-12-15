# 14 Working with AI: the playbook

This is the process for building the feature **with Claude as the programmer and you as the product owner and
reviewer**. It exists because an AI session forgets, sounds sure when it is wrong, and will happily build the wrong
thing quickly. The cure is the same as for a junior team: written specs, small tasks, tests first, evidence, review.

## 1. The one rule
**The documents are the source of truth, not the chat.** A session may be lost at any time (context ends, the
computer restarts). If a decision is only in the chat, it does not exist. Every decision goes to a file in this folder or to
`docs/DECISIONS.md`, and every task starts by reading the files it needs, not by remembering.

## 2. Who does what
| Who | Does | Does not |
|---|---|---|
| **You** | decide scope and priorities; accept gates; run deploys and commits; test on real phones; own secrets | write code you do not understand yet (you are learning: ask for the predict-build-observe-break loop) |
| **Claude (main session)** | reads the docs; writes the tests first; writes the code; runs `validate.js` and the tests; reports evidence; updates docs and the mistakes log | deploy, commit, touch the cloud server, read or print secrets, decide scope, claim "done" without evidence |
| **Claude (review run)** | a **fresh** session or subagent that gets the diff and the spec, not my explanation, and looks for bugs and spec gaps | change code in the same pass it reviews |
| **Subagents** (Explore, Plan, general-purpose) | search the code, make a plan for a hard task, run independent checks in parallel | make decisions, or run in a burst without a reason |
| **Tools** | `node quality/validate.js`, `go test`, `flutter analyze/test`, `vitest`, `tsc`, `eslint`, e2e, the load tool | be skipped because they are slow |

## 3. The loop for every task (SDLC in miniature)
```
 1 Read      the task brief and the documents it names (never from memory)
 2 Predict   you say what you expect to happen and why  (learning loop; Claude waits for it when the task is new)
 3 Test red  write the tests first, from the AC ids; run them; they must FAIL for the right reason
 4 Build     the smallest code that makes them pass; follow the existing style
 5 Observe   run, look at the real output; for media, look at the stats and the screen
 6 Break     change the rule on purpose; the test must fail; put it back
 7 Validate  `node quality/validate.js --fast` after changes; `node quality/validate.js` before saying done
 8 Evidence  say what ran, what did not, and the check you can run to see it yourself
 9 Record    update docs, traceability row, mistakes log (rule 2), decision record if a choice was made
10 Review    a second pass by a fresh run (section 5)
11 Hand over commit message for you; you commit; you deploy when you decide
```
Steps 2 and 6 are the ones that teach. They are not skipped to save time (`CLAUDE.md` rule 5). When Claude is
wrong, grade the answer plainly and name the exact misconception.

## 4. The task brief (the unit of work)
A task is small: **one session, one concern, at most about 300 changed lines**, one or two packages. A large item in
`12` section 4 is split until it fits. Template (copy into the prompt, or save as `tasks/Gx-NN.md`):

```
TASK Gx-NN: <short name>
GOAL      One sentence: what is true when this is done.
DOCS      Read first: 04 section _, 05 section _, 06 section _, 07 section _ (list the exact sections).
RULES     FR/AC ids this must satisfy: FR-__, AC-__-_ ...
FILES     May change:    <paths>
          May add:       <paths>
          Must NOT touch: <paths>   (for example the 1:1 handlers, generated files, secrets)
TESTS     Write first, they must fail: <test ids and names from 11>
BREAK     The break check: change <rule> and the test <name> must fail.
DONE      validate.js 0 errors; tests green; docs rows updated; evidence written.
NOT NOW   Things that look related but are out of scope for this task.
OPEN      Questions only you can answer (Claude asks before coding, not after).
```
**Example (G1-03):**
```
TASK G1-03: accept and decline for a group invite
GOAL      An invited person can accept (seat given, ticket returned) or decline; both change the snapshot version once.
DOCS      05 sections 2,3,4; 06 sections 2,3,8; 07 section 1
RULES     FR-11; AC-11-3, AC-13-2 (decline or miss continues the call; two accepts for the last place: one wins)
FILES     May change: internal/calls/store.go, internal/calls/group.go, internal/events/socket.go
          May add:    internal/calls/group_accept_test.go
          Must NOT touch: internal/simulcast, 0001/0002 migrations, 1:1 handlers' behaviour
TESTS     T-STORE-01 (accept, decline), T-STORE-10 (version rises once), T-DATA-03 for the last free seat
BREAK     Remove the capacity check: T-DATA-03 must fail
```

## 5. Review passes (the "second pair of eyes")
Why: the session that wrote the code believes it is right. A fresh run, given only the **spec and the diff**, finds
different things.
1. **Self check by the writer** before handing over: re-read the diff against the AC list; list assumptions.
2. **Fresh review** by a new session or the `code-review` skill (give it `git diff` and the documents named in the
   task; **do not** give it the writer's explanation or conclusion). Findings are fixed or answered; an answer
   that a finding is wrong must name the test or code line that shows it.
3. **Security review** with the `security-review` skill for every task that touches auth, tickets, links, host powers,
   rate limits, logs, or the database (all of G1, G6, and parts of G2). The threat table in `10` is the checklist.
4. **Gate review** at the end of each milestone: someone (you, with a fresh Claude run) walks the gate list in `12`,
   reads the report, and tries two things that are not in the tests.
5. A defect found in review or by you becomes a row in `quality/MISTAKES.md` and, where code can show it, a detector in
   `quality/validate.js` with a fixture (`CLAUDE.md` rule 2).

## 6. Guardrails: secrets and private information
These come from `CLAUDE.md`, the memory and `10_SECURITY.md`; they apply to **every** AI session, including review
runs and subagents.
- Never print, paste, log or read into the chat: `db/.env`, `db/firebase-key.json`, `android/app/google-services.json`,
  `.mcp.json`, `C:\keys\oracle.key`, DuckDNS token, Vercel tokens, `.env.local`. Never copy `evie` business code or
  secrets (read-only reference).
- Prompts to any outside service (search, documentation, other tools) must not contain your name, email, project name,
  domain, IPs, call ids or user ids unless you ask for it.
- Logs and test output pasted into a prompt are read first and redacted: no tokens, no links with `#...`, no push tokens.
- Never run network or server commands against the cloud VM from an AI session; commands are given to you to run
  (an earlier SSH attempt was blocked for this reason, and that is correct).
- Dependencies: no new library without telling you what it is, why, its licence and size; versions are read from the
  lock files, not assumed.
- Test data uses made-up names and local accounts only.
- Cryptography: only platform primitives (WebCrypto, the plugin's frame encryptor, `crypto/rand`, a maintained Dart package); no
  custom cipher, key derivation or "temporary" shortcut. Key-handling code gets the `security-review` skill **and your own read**
  before a gate passes (`16` section 8). No key, envelope, fingerprint, call key or TURN credential in a log, prompt or screenshot.

## 7. Keeping context across sessions
| Tool | Use |
|---|---|
| This folder | the plan; every session starts with `README.md` then the task brief |
| `CLAUDE.md` (project) | the rules that apply to every change; keep it short; add a rule when the same mistake happens twice |
| Memory (`MEMORY.md` index) | who you are, how you like to work, the goal, the mistakes register; **not** code or the plan |
| `reports/Gx.md` | what was done and proved; the next session starts from the last report |
| `quality/MISTAKES.md` | the lessons; the detector is the memory that does not fade |
| `docs/DECISIONS.md` | why, not what; one ADR per decision that is costly to undo |
| Git history | what changed; commit messages say why (they are written by me, committed by you) |
Practice: one milestone per long session; at about 70% of the context, stop and write the report and the next-task brief
into files; start a fresh session from those files. Do not rely on "summarised" context for numbers or ids: re-read.

## 8. Prompts that work (short, concrete)
- **Start a task:** "Read `docs/group-call/README.md`, then TASK G1-03 below. Do steps 1 to 3 only (read, tell me your
  prediction questions, write the failing tests). Stop before writing production code."
- **Build:** "Make the failing tests pass with the smallest change. Show me the diff summary and the test output."
- **Break check:** "Change `<rule>` on purpose, run the named test, show it failing, then restore it."
- **Fresh review:** "You have not seen this code. Here are the spec sections and the diff. List defects against the AC
  ids, with a failing scenario for each. Do not suggest style changes. If nothing is wrong say so."
- **Security review:** "Use the threat table in `10_SECURITY.md`. For each row say which test covers it. List any row
  without a test."
- **Estimate check:** "Which of the open items in `01` section 12 block this task? List questions I must answer first."
- **Stuck:** "Do not try a fourth fix. State what you know, what you assumed, and the cheapest experiment that tells
  the two apart."

## 9. How AI work fails, and the counter
| Failure | Example here | Counter |
|---|---|---|
| Confident wrong API | inventing a `flutter_webrtc` or Pion call that does not exist | read the dependency source or docs for the version in the lock file; G0 spikes prove calls before design leans on them |
| Plausible but unspecified behaviour | choosing who becomes host "naturally" | the rule is in `07`; the task names the section; a test per rule |
| Fixing the test, not the code | weakening a detector to pass `validate.js` | `CLAUDE.md` rule 3 forbids it; the diff of `validate.js` is reviewed |
| Big bang change | one session rewriting store, protocol and UI | task size limit; `Must NOT touch` list |
| Drift between three apps | Dart and TypeScript layouts differing | one vectors file; contract fixtures; M-rule that compares copies |
| Context loss | repeating a closed decision | ADRs and reports; the first step of each task is reading |
| Skipped verification | "it should work" | rule 4: say what ran and what did not; the check you can run |
| Scope creep | adding chat or reactions | PRD non-goals; change control (`12` section 7) |
| Unsafe actions | deploy, SSH, deleting data | AI does not deploy or touch the cloud; destructive steps need your yes |
| Over-trust in numbers | quoting a capacity from one `top` reading | numbers carry their source and date (`03`); load tool numbers replace estimates |
| Silent dependency or licence change | adding a package | rule in section 6 |
| Invented cryptography | a custom cipher, or a "simple" key scheme to make the interop pass | `16` section 8: platform primitives and shared vectors only; security review; your read |
| "Not possible" said from memory | the line in `04` that E2EE was impossible (mistake P62) | grep the decision records and the code first, and quote the file in the sentence |

## 10. What the AI must not decide alone
Scope; a change to a use case or a default; a new dependency; a database change that deletes or rewrites data; a
protocol change that breaks an older app; any deploy; any spending; anything involving secrets or cryptography; a gate being passed.
For these the AI writes a short options note (two options, a recommendation) and waits.

## 11. Using agents and parallel work sensibly
- **Explore** subagent: "where is X handled?" across many files. **Plan** subagent: a plan for a hard task before coding
  (G0 spikes, the allocator). Both are read-only.
- Parallel runs only for independent work: for example, Dart and TypeScript layout engines from the **same** vectors file
  can be built in parallel after the vectors are fixed; the store and the UI cannot.
- Cost: every parallel run spends tokens; use one only when it saves your waiting time or gives a second, independent look.
- Never let two runs edit the same file.

## 12. Definition of done (restated for AI work)
A task is done when: the tests that were red are green; the break check was shown; `node quality/validate.js` has 0
errors; the evidence says what ran, what did not and how you can check; the documents, traceability row and mistakes log
are updated; the fresh review has no open finding; and the commit message is handed to you. **Not** when the code
"looks right".

## 13. How to read this plan if you only have an hour
1. `README.md` and `01_PRD.md` (what and why). 2. `03_NFR_CAPACITY.md` (can the server do it). 3. `04_ARCHITECTURE.md`
section 4 (the big decision and the G0 proof). 4. `12_DELIVERY_PLAN.md` (order and gates). 5. Ask for G0.

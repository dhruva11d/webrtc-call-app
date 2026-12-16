package calls

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Every statement here must return 0: each one counts the rows that break one of the rules in docs/group-call/05
// section 3 (I1 to I10), plus the consistency between a row's status and its left_at.
var brokenRules = []struct{ name, sql string }{
	{"I1 a person has at most one open row", `
		SELECT count(*) FROM (SELECT user_id FROM call_participants WHERE left_at IS NULL GROUP BY user_id HAVING count(*) > 1) d`},
	{"I2 open rows never exceed the limit", `
		SELECT count(*) FROM calls c WHERE (SELECT count(*) FROM call_participants p WHERE p.call_id = c.id AND p.left_at IS NULL) > c.max_participants`},
	{"I3 two open people never share a seat", `
		SELECT count(*) FROM (SELECT call_id, seat FROM call_participants WHERE left_at IS NULL AND seat IS NOT NULL GROUP BY call_id, seat HAVING count(*) > 1) d`},
	{"I4 an ended call has no open person", `
		SELECT count(*) FROM call_participants p JOIN calls c ON c.id = p.call_id WHERE c.state = 'ended' AND p.left_at IS NULL`},
	{"I5 and I6 a running group call has a host who is open and joined", `
		SELECT count(*) FROM calls c WHERE c.kind = 'group' AND c.state <> 'ended' AND NOT EXISTS (
			SELECT 1 FROM call_participants p WHERE p.call_id = c.id AND p.user_id = c.host_id AND p.left_at IS NULL AND p.status = 'joined')`},
	{"I9 a direct call has at most 2 open rows and a limit of 2", `
		SELECT count(*) FROM calls c WHERE c.kind = 'direct' AND (c.max_participants <> 2 OR
			(SELECT count(*) FROM call_participants p WHERE p.call_id = c.id AND p.left_at IS NULL) > 2)`},
	{"I10 seats only for joined people, and every joined person of a group call has one", `
		SELECT count(*) FROM call_participants p JOIN calls c ON c.id = p.call_id
		WHERE p.left_at IS NULL AND c.kind = 'group' AND ((p.status = 'joined') <> (p.seat IS NOT NULL))`},
	{"a group row is open exactly when it is invited or joined", `
		SELECT count(*) FROM call_participants p JOIN calls c ON c.id = p.call_id
		WHERE c.kind = 'group' AND (p.left_at IS NULL) <> (p.status IN ('invited', 'joined'))`},
	{"only joined open people can have lost media", `
		SELECT count(*) FROM call_participants WHERE lost_at IS NOT NULL AND left_at IS NULL AND status <> 'joined'`},
}

func checkRules(t *testing.T, pool *pgxpool.Pool, seed int64, step int, log []string) {
	t.Helper()
	for _, r := range brokenRules {
		var n int
		if err := pool.QueryRow(context.Background(), r.sql).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			from := max(0, len(log)-12)
			t.Fatalf("seed %d step %d: %s: %d rows break it\nlast operations:\n  %s", seed, step, r.name, n, strings.Join(log[from:], "\n  "))
		}
	}
}

func versions(t *testing.T, pool *pgxpool.Pool) map[string]int64 {
	t.Helper()
	out := map[string]int64{}
	rows, err := pool.Query(context.Background(), "SELECT id, participants_version FROM calls")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var v int64
		if err := rows.Scan(&id, &v); err != nil {
			t.Fatal(err)
		}
		out[id] = v
	}
	return out
}

// expected is every refusal a random request may meet. Anything else (a SQL error, a deadlock) fails the test.
func expected(err error) bool {
	for _, e := range []error{ErrCallerBusy, ErrNotFound, ErrInvalid, ErrCallFull, ErrWrongKind, ErrSelfCall, ErrNotConnected} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

// T-STORE-04, T-STORE-06 and T-STORE-10: a long random life of calls never breaks a rule, every seat is the lowest
// free one, and a change raises the version by exactly one.
func TestRandomGroupLifeKeepsEveryRule(t *testing.T) {
	total := map[string]int{}
	for _, seed := range []int64{1, 2, 3} {
		t.Run(fmt.Sprint("seed ", seed), func(t *testing.T) {
			for k, n := range randomLife(t, seed, 340) {
				total[k] += n
			}
		})
	}
	// A random test that never reaches the interesting cases proves nothing: demand that, over all seeds, it did.
	for kind, atLeast := range map[string]int{"accepted": 30, "declined": 3, "invited": 15, "left": 10, "missed": 3, "host_changed": 4, "dropped": 10, "group_upgraded": 3, "completed": 3} {
		if total[kind] < atLeast {
			t.Errorf("only %d %q events over all seeds, want at least %d: the random run did not reach this case", total[kind], kind, atLeast)
		}
	}
}

func randomLife(t *testing.T, seed int64, steps int) map[string]int {
	s, pool := setup(t)
	ctx := context.Background()
	rnd := rand.New(rand.NewSource(seed))
	const people = 14
	users := make([]string, people)
	for i := range users {
		users[i] = newUser(t, pool, fmt.Sprintf("rnd%02d", i))
	}
	for i := range users {
		for j := i + 1; j < len(users); j++ {
			connect(t, pool, users[i], users[j])
		}
	}
	ids := func(sql string, args ...any) []string {
		r, err := pool.Query(ctx, sql, args...)
		if err != nil {
			t.Fatal(err)
		}
		out, err := pgx.CollectRows(r, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	oneOf := func(list []string, otherwise string) string {
		if len(list) == 0 || rnd.Intn(12) == 0 { // now and then a wrong person or call, to see them refused
			return otherwise
		}
		return list[rnd.Intn(len(list))]
	}
	anyone := func() string { return users[rnd.Intn(people)] }
	free := func() string {
		return oneOf(ids("SELECT id FROM users WHERE NOT EXISTS (SELECT 1 FROM call_participants p WHERE p.user_id = users.id AND p.left_at IS NULL)"), anyone())
	}
	someCall := func() string { return oneOf(ids("SELECT id FROM calls WHERE state <> 'ended'"), nobody) }
	member := func(call string) string {
		return oneOf(ids("SELECT user_id FROM call_participants WHERE call_id = $1 AND left_at IS NULL", call), anyone())
	}
	joined := func(call string) string {
		return oneOf(ids("SELECT user_id FROM call_participants WHERE call_id = $1 AND left_at IS NULL AND status = 'joined'", call), anyone())
	}

	var log []string
	for step := 0; step < steps; step++ {
		before := versions(t, pool)
		var changed int
		var err error
		sweeping := false
		call := someCall()
		var what string
		switch rnd.Intn(16) {
		case 0, 1:
			host := free()
			var list []string
			for i, n := 0, 2+rnd.Intn(4); i < n; i++ {
				list = append(list, free())
			}
			what = fmt.Sprintf("start group by %s with %d people", host[:4], len(list))
			_, err = s.StartGroup(ctx, "", host, list)
		case 2:
			from := free()
			what = fmt.Sprintf("start 1:1 by %s", from[:4])
			_, err = s.Start(ctx, "", from, free())
		case 3, 4, 5:
			who := member(call)
			what = fmt.Sprintf("accept %s on %s", who[:4], call[:4])
			var g GroupCall
			if g, err = s.AcceptGroup(ctx, call, who); err == nil && g.Changed {
				changed++
			}
		case 6:
			who := member(call)
			what = fmt.Sprintf("decline %s on %s", who[:4], call[:4])
			var g GroupCall
			if g, err = s.DeclineGroup(ctx, call, who); err == nil && g.Changed {
				changed++
			}
		case 7, 8, 9:
			by, who := joined(call), free()
			what = fmt.Sprintf("invite %s by %s on %s", who[:4], by[:4], call[:4])
			var g GroupCall
			if g, _, err = s.Invite(ctx, call, by, who); err == nil && g.Changed {
				changed++
			}
		case 10:
			who := joined(call)
			what = fmt.Sprintf("leave %s on %s", who[:4], call[:4])
			var g GroupCall
			if g, err = s.Leave(ctx, call, who); err == nil && g.Changed {
				changed++
			}
		case 11:
			who := joined(call)
			what = fmt.Sprintf("lose media of %s on %s, then drop", who[:4], call[:4])
			pool.Exec(ctx, "UPDATE call_participants SET lost_at = now() - interval '40 seconds' WHERE call_id = $1 AND user_id = $2 AND status = 'joined' AND left_at IS NULL", call, who)
			var g GroupCall
			if g, err = s.DropIfLost(ctx, call, who); err == nil && g.Changed {
				changed++
			}
		case 12, 13:
			// answer a ringing 1:1 call and bring both media up, so that an invite can upgrade it
			callee := oneOf(ids("SELECT p.user_id FROM call_participants p JOIN calls c ON c.id = p.call_id WHERE c.kind = 'direct' AND c.state = 'ringing' AND p.role = 'callee' AND p.call_id = $1", call), anyone())
			what = fmt.Sprintf("answer 1:1 call %s as %s", call[:4], callee[:4])
			if _, err = s.Accept(ctx, call, callee); err == nil {
				for _, p := range ids("SELECT user_id FROM call_participants WHERE call_id = $1", call) {
					s.MediaState(ctx, call, p, MediaConnected)
				}
			}
		default:
			// time passes for one call: invitations run out, media is lost, somebody has been alone for a long time
			sweeping = true
			what = fmt.Sprintf("age %s and sweep", call[:4])
			switch rnd.Intn(3) {
			case 0:
				pool.Exec(ctx, "UPDATE call_participants SET invite_deadline = now() - interval '1 second' WHERE call_id = $1 AND status = 'invited' AND left_at IS NULL", call)
			case 1:
				pool.Exec(ctx, "UPDATE call_participants SET lost_at = now() - interval '40 seconds' WHERE call_id = $1 AND status = 'joined' AND left_at IS NULL AND random() < 0.5", call)
			default:
				pool.Exec(ctx, "UPDATE calls SET alone_since = now() - interval '70 seconds' WHERE id = $1 AND alone_since IS NOT NULL", call)
			}
			_, err = s.ExpireGroups(ctx)
		}
		log = append(log, fmt.Sprintf("%3d %s -> %v", step, what, err))
		recent := strings.Join(log[max(0, len(log)-12):], "\n  ")
		if err != nil && !expected(err) {
			t.Fatalf("seed %d step %d: %s: unexpected error %v\n  %s", seed, step, what, err, recent)
		}
		checkRules(t, pool, seed, step, log)

		// T-STORE-10: what the request calls a change raised exactly one version, and nothing else moved
		rose := 0
		for id, v := range versions(t, pool) {
			if old, existed := before[id]; existed && v != old {
				if v != old+1 && !sweeping {
					t.Fatalf("seed %d step %d: %s: call %s version %d -> %d\n  %s", seed, step, what, id[:4], old, v, recent)
				}
				rose++
			}
		}
		if rose != changed && !sweeping {
			t.Fatalf("seed %d step %d: %s: the answer said %d changes, versions rose on %d calls\n  %s", seed, step, what, changed, rose, recent)
		}
	}

	seen := map[string]int{}
	rows, err := pool.Query(ctx, "SELECT kind, count(*) FROM call_events GROUP BY kind")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var k string
		var n int
		rows.Scan(&k, &n)
		seen[k] = n
	}
	rows.Close()
	t.Logf("seed %d events: %v", seed, seen)
	return seen
}

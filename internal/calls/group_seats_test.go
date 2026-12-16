package calls

import (
	"context"
	"math/rand"
	"slices"
	"testing"
)

// T-STORE-06 against a model: ten places, people accept and leave in random order, and every accept must get the
// lowest seat that is free in a plain list kept by the test.
func TestEverySeatGivenIsTheLowestFreeOneAgainstAModel(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	for _, seed := range []int64{1, 2, 3} {
		rnd := rand.New(rand.NewSource(seed))
		g, host, others := accepted(t, s, pool, "sm"+string(rune('a'+seed)), 9, 0)
		taken := map[string]int{host: 0} // who holds which seat, in the model
		lowestFree := func() int {
			for n := 0; n < 10; n++ {
				if !slices.Contains(mapValues(taken), n) {
					return n
				}
			}
			return -1
		}
		invited := slices.Clone(others)
		for step := 0; step < 120; step++ {
			if rnd.Intn(5) < 3 && len(invited) > 0 { // accept
				i := rnd.Intn(len(invited))
				who := invited[i]
				want := lowestFree()
				got, err := s.AcceptGroup(ctx, g.ID, who)
				if err != nil || got.MySeat != want {
					t.Fatalf("seed %d step %d: accept got seat %d (%v), the lowest free seat is %d; model %v", seed, step, got.MySeat, err, want, taken)
				}
				taken[who] = want
				invited = slices.Delete(invited, i, i+1)
			} else { // somebody who is inside, never the host, leaves and can be invited and accept again
				var inside []string
				for u := range taken {
					if u != host {
						inside = append(inside, u)
					}
				}
				if len(inside) == 0 {
					continue
				}
				slices.Sort(inside)
				who := inside[rnd.Intn(len(inside))]
				if _, err := s.Leave(ctx, g.ID, who); err != nil {
					t.Fatal(err)
				}
				delete(taken, who)
				if _, out, err := s.Invite(ctx, g.ID, host, who); err != nil || out != Invited {
					t.Fatalf("seed %d step %d: re-invite: %v %v", seed, step, out, err)
				}
				invited = append(invited, who)
			}
		}
		// the database agrees with the model about who sits where
		for u, n := range taken {
			if r := rows(t, pool, g.ID)[u]; r.seat == nil || *r.seat != n {
				t.Fatalf("seed %d: %s: row %+v, model seat %d", seed, u[:4], r, n)
			}
		}
	}
}

func mapValues(m map[string]int) []int {
	out := make([]int, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

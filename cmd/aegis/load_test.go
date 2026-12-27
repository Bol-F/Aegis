package main

import (
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Bol-F/Aegis/tests/integration/pgtest"
)

// M5: a measurement, not a check. AEGIS_LOAD names the rates in calls per
// second, for example 10,50,100. Four of five calls are reads and one is a
// denial, from twelve agents. The database is on a disk then, and shows every
// 20 ms what the connections of the gateway wait for.
func TestLoad(t *testing.T) {
	rates := os.Getenv(pgtest.OnDisk)
	if rates == "" {
		t.Skip("AEGIS_LOAD is not set")
	}
	period := 15 * time.Second
	c := newReviewed(t, func(c *Config) {
		// Everything else is the default, also the deadline of a decision, which
		// other tests raise.
		c.Limits = LimitsConfig{AgentPerSecond: 100, AgentBurst: 200}
		c.defaults()
	})
	var tokens, rules []string
	for i := range 12 {
		r := c.otto.do("POST", "/api/v1/agents", fmt.Sprintf(`{"name":"load-%02d","owner_id":%q}`, i, c.personID("oona")))
		if r.status != 201 {
			t.Fatalf("%d %s", r.status, r.body)
		}
		tokens = append(tokens, r.json["token"].(string))
		rules = append(rules, fmt.Sprintf("load-%02d incident.get allow", i), fmt.Sprintf("load-%02d incident.close deny", i))
	}
	if r := c.grant(c.otto, rules...); r.status != 201 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	for text := range strings.SplitSeq("10,"+rates, ",") {
		rate, err := strconv.Atoi(text)
		if err != nil || rate < 1 {
			t.Fatal("AEGIS_LOAD must name rates such as 10,50,100")
		}
		c.measure(tokens, rate, period)
	}
	c.checkLedger()
}

func (c *reviewed) measure(tokens []string, rate int, period time.Duration) {
	c.t.Helper()
	var mu sync.Mutex
	took, waits, busy := map[string][]time.Duration{}, map[string]int{}, map[int]int{}
	stop, sampled := make(chan struct{}), make(chan int)
	go func() {
		n := 0
		conn := c.db.Admin(c.t)
		for tick := time.NewTicker(20 * time.Millisecond); ; n++ {
			// The first in line waits for the transaction that holds the row, and
			// still holds the place in line, which names the table.
			rows, err := conn.Query(c.t.Context(), `SELECT CASE WHEN a.wait_event = 'ClientRead' THEN 'the gateway computes' WHEN a.wait_event_type = 'Lock' THEN 'a row of ' || coalesce(l.held, 'another table')
					ELSE coalesce(a.wait_event_type || ':' || a.wait_event, 'the database computes') END, count(*)
				FROM pg_stat_activity a LEFT JOIN LATERAL (SELECT min(relation::regclass::text) AS held FROM pg_locks WHERE pid = a.pid AND locktype = 'tuple') l ON true
				WHERE a.usename = 'aegis_enforce' AND a.state <> 'idle' GROUP BY 1`)
			if err != nil {
				break
			}
			var name string
			total, count := 0, 0
			for rows.Next() {
				if rows.Scan(&name, &count) == nil {
					waits[name], total = waits[name]+count, total+count
				}
			}
			busy[total]++
			select {
			case <-stop:
				tick.Stop()
				sampled <- n
				return
			case <-tick.C:
			}
		}
		<-stop
		sampled <- n
	}()
	var wait sync.WaitGroup
	begin, n := time.Now(), 0
	for tick := time.NewTicker(time.Second / time.Duration(rate)); time.Since(begin) < period; n++ {
		body, token := getBody, tokens[n%len(tokens)]
		if n%5 == 4 {
			body = closeBody
		}
		wait.Go(func() {
			from := time.Now()
			r := c.call(body, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) })
			reason, _ := r.json["reason"].(string)
			if strings.HasPrefix(reason, "test_rule_") {
				reason = "denied by the policy"
			}
			mu.Lock()
			defer mu.Unlock()
			key := fmt.Sprintf("%d %s", r.status, reason)
			took[key] = append(took[key], time.Since(from))
		})
		<-tick.C
	}
	wait.Wait()
	spent := time.Since(begin)
	close(stop)
	samples := <-sampled
	fmt.Printf("\n%d calls per second for %v: %d calls, answered at %.1f per second\n", rate, period, n, float64(n)/spent.Seconds())
	for _, key := range slices.Sorted(maps.Keys(took)) {
		all := took[key]
		slices.Sort(all)
		at := func(p float64) float64 { return float64(all[int(p*float64(len(all)-1)+0.5)].Microseconds()) / 1000 }
		fmt.Printf("  %-28s %6d calls, ms p50 %6.1f p95 %6.1f p99 %6.1f\n", key, len(all), at(.5), at(.95), at(.99))
	}
	full, sum := 0, 0
	for used, times := range busy {
		sum += used * times
		if used >= enforceConns {
			full += times
		}
	}
	fmt.Printf("  connections of enforcement: %.1f of %d in use, all of them in %.0f%% of %d looks\n", float64(sum)/float64(max(1, samples)), enforceConns, 100*float64(full)/float64(max(1, samples)), samples)
	for _, name := range slices.SortedFunc(maps.Keys(waits), func(a, b string) int { return waits[b] - waits[a] }) {
		fmt.Printf("    %4.0f%% %s\n", 100*float64(waits[name])/float64(max(1, sum)), name)
	}
}

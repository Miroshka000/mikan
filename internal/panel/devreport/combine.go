package devreport

// inboundResult is one inbound of a report: its results combined (combine) and judged
// (classify). It is one row of device_reports.
type inboundResult struct {
	inbound   int64
	node      int64
	transport string
	outcome   Outcome
	ms        int  // the shortest latency an ok result told; 0 none
	blocked   bool // it alone failed: see classify
}

// combine makes one result of each inbound's, in the order the inbounds first come: ok when
// any of them got through, with the shortest latency told; else the first one's outcome. A
// result with no outcome ("") is left out.
func combine(results []Result) []inboundResult {
	out := make([]inboundResult, 0, len(results))
	index := make(map[int64]int, len(results)) // inbound → its place in out
	for _, r := range results {
		o, ok := ParseOutcome(string(r.Outcome))
		if !ok {
			continue
		}
		i, seen := index[r.Inbound]
		if !seen {
			i = len(out)
			index[r.Inbound] = i
			out = append(out, inboundResult{inbound: r.Inbound, node: r.Node, transport: r.Transport, outcome: o})
		}
		if o != OK {
			continue
		}
		c := &out[i]
		if c.outcome != OK {
			c.outcome, c.ms = OK, 0
		}
		if r.Ms > 0 && (c.ms == 0 || r.Ms < c.ms) {
			c.ms = r.Ms
		}
	}
	return out
}

// classify marks the inbounds a report shows cut off alone: one that failed, not on its
// server's name (dns), while two other inbounds of its node got through, one of them over
// its transport. The node and the device's network work, so what fails is this inbound's
// port or site.
func classify(rows []inboundResult) []inboundResult {
	type path struct {
		node      int64
		transport string
	}
	okNode, okPath := map[int64]int{}, map[path]int{}
	for _, r := range rows {
		if r.outcome == OK {
			okNode[r.node]++
			okPath[path{r.node, r.transport}]++
		}
	}
	for i, r := range rows {
		rows[i].blocked = r.outcome.Failed() && r.outcome != DNS && r.transport != "" &&
			okNode[r.node] >= 2 && okPath[path{r.node, r.transport}] > 0
	}
	return rows
}

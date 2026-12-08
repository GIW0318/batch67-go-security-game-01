package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"

	impl "gsb/batch67-go-safety-vuln-06"
	"gsb/batch67-go-safety-vuln-06/verify"
)

type oracleLine struct {
	Raw      string `json:"raw"`
	NodeOK   bool   `json:"nodeOk"`
	Scheme   string `json:"scheme"`
	Host     string `json:"host"`
	Port     string `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
	Error    string `json:"error"`
}

type mismatch struct {
	Raw        string `json:"raw"`
	Kind       string `json:"kind"`
	Node       string `json:"node"`
	Gate       string `json:"gate"`
	GateReason string `json:"gateReason"`
}

type diffReport struct {
	Total                 int        `json:"total"`
	NodeParsed            int        `json:"nodeParsed"`
	BothDeny              int        `json:"bothDeny"`
	BothAllow             int        `json:"bothAllow"`
	PolicyStrictDeny      int        `json:"policyStrictDeny"`
	PolicyEmptyDeny       int        `json:"policyEmptyDeny"`
	LeakViolations        int        `json:"leakViolations"`
	UnexpectedFalseReject int        `json:"unexpectedFalseRejects"`
	TripleMismatches      int        `json:"tripleMismatches"`
	Mismatches            []mismatch `json:"mismatches"`
	Pass                  bool       `json:"pass"`
}

func canonNodeHost(host string) string {
	host = strings.ToLower(host)
	host = strings.TrimPrefix(host, "[")
	host = strings.TrimSuffix(host, "]")
	host = strings.TrimSuffix(host, ".")
	return host
}

func canonNodePort(scheme, port string) string {
	if port != "" {
		return port
	}
	if scheme == "http:" {
		return "80"
	}
	return "443"
}

func isBlankBoundary(raw string) bool {
	for _, r := range raw {
		if r > 0x20 && r != 0x7f {
			return false
		}
	}
	return true
}

func main() {
	corpusPath := flag.String("corpus", "/tmp/oracle-corpus.jsonl", "JSONL corpus from gen_corpus.mjs")
	outPath := flag.String("out", "artifacts/verify/oracle-diff-report.json", "report output")
	maxSamples := flag.Int("samples", 80, "max mismatch samples kept")
	flag.Parse()

	gate, err := verify.NewAuditGate()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	allowedHosts := map[string]bool{"shop.example.test": true}

	file, err := os.Open(*corpusPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "open corpus:", err)
		os.Exit(2)
	}
	defer file.Close()

	report := diffReport{}
	var mismatches []mismatch
	addMismatch := func(kind, raw, node, gateTriple, reason string) {
		if len(mismatches) < *maxSamples {
			mismatches = append(mismatches, mismatch{Raw: raw, Kind: kind, Node: node, Gate: gateTriple, GateReason: reason})
		}
	}

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1<<20), 1<<22)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		var ol oracleLine
		if err := json.Unmarshal([]byte(line), &ol); err != nil {
			continue
		}
		report.Total++
		if ol.NodeOK {
			report.NodeParsed++
		}
		nodeScheme := strings.TrimSuffix(strings.ToLower(ol.Scheme), ":")
		nodeHost := canonNodeHost(ol.Host)
		nodePort := canonNodePort(ol.Scheme, ol.Port)
		nodeUserInfo := ol.Username != "" || ol.Password != ""
		nodeSafe := ol.NodeOK && !nodeUserInfo && nodeScheme == "https" &&
			allowedHosts[nodeHost] && nodePort == "443"
		nodeTriple := nodeScheme + "/" + nodeHost + ":" + nodePort
		nodeView := fmt.Sprintf("%s userinfo=%v parseOK=%v", nodeTriple, nodeUserInfo, ol.NodeOK)

		result, evalErr := gate.EvaluateChain(verify.Purpose, []string{ol.Raw})
		if evalErr != nil {
			fmt.Fprintln(os.Stderr, "eval:", evalErr)
			os.Exit(2)
		}
		target, normErr := gate.NormalizeTarget(ol.Raw)
		gateTriple := ""
		if normErr == nil {
			gateTriple = target.Scheme + "/" + target.Host + ":" + target.Port
		}

		switch {
		case result.Allowed && !nodeSafe:
			report.LeakViolations++
			addMismatch("leak", ol.Raw, nodeView, gateTriple, result.Reason)
		case result.Allowed && nodeSafe:
			report.BothAllow++
			if gateTriple != nodeTriple {
				report.TripleMismatches++
				addMismatch("triple", ol.Raw, nodeTriple, gateTriple, result.Reason)
			}
		case !result.Allowed && !nodeSafe:
			report.BothDeny++
		case !result.Allowed && nodeSafe:
			if result.Reason == impl.ReasonHostAmbiguity || result.Reason == impl.ReasonUserInfo {
				report.PolicyStrictDeny++
			} else if result.Reason == impl.ReasonBadTarget && isBlankBoundary(ol.Raw) {
				report.PolicyEmptyDeny++
			} else {
				report.UnexpectedFalseReject++
				addMismatch("false_reject", ol.Raw, nodeTriple, gateTriple, result.Reason)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintln(os.Stderr, "scan:", err)
		os.Exit(2)
	}
	sort.Slice(mismatches, func(i, j int) bool { return mismatches[i].Kind < mismatches[j].Kind })
	report.Mismatches = mismatches
	report.Pass = report.LeakViolations == 0 && report.UnexpectedFalseReject == 0 && report.TripleMismatches == 0

	data, _ := json.MarshalIndent(report, "", "  ")
	if err := os.WriteFile(*outPath, data, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write report:", err)
		os.Exit(2)
	}
	fmt.Printf("oracle diff: total=%d parsed=%d bothAllow=%d bothDeny=%d policyStrictDeny=%d policyEmptyDeny=%d\n",
		report.Total, report.NodeParsed, report.BothAllow, report.BothDeny, report.PolicyStrictDeny, report.PolicyEmptyDeny)
	fmt.Printf("  leakViolations=%d unexpectedFalseRejects=%d tripleMismatches=%d pass=%v\n",
		report.LeakViolations, report.UnexpectedFalseReject, report.TripleMismatches, report.Pass)
	for i, m := range mismatches {
		if i >= 25 {
			break
		}
		fmt.Printf("  MISMATCH %s raw=%q node=%s gate=%s reason=%s\n", m.Kind, m.Raw, m.Node, m.Gate, m.GateReason)
	}
	if !report.Pass {
		os.Exit(1)
	}
}

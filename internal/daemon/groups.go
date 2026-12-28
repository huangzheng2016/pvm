package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/huangzheng2016/pvm/internal/cluster"
	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/gateway"
	"github.com/huangzheng2016/pvm/internal/gw/rules"
)

// checkTargetNamespace enforces a single collision-free namespace across
// reserved route names, registered exits, exit groups, and split-rule groups.
// kind is the entity being created/updated ("exit", "exit-group", "rule-group").
func (s *Server) checkTargetNamespace(kind, name string) error {
	if !exit.ValidName(name) {
		return fmt.Errorf("invalid name %q (letters, digits, '_' or '-', starting with a letter)", name)
	}
	if exit.Reserved(name) {
		return fmt.Errorf("name %q is reserved for routes; choose another name", name)
	}
	if kind != "exit" {
		if _, err := exit.LoadEntry(filepath.Join(s.P.Home, "exits"), name); err == nil {
			return fmt.Errorf("name %q is already used by an exit", name)
		}
	}
	if kind != "exit-group" {
		if _, err := exit.GetGroup(s.P.ExitGroupsFile(), name); err == nil {
			return fmt.Errorf("name %q is already used by an exit group", name)
		}
	}
	if kind != "rule-group" {
		if cl := s.Clusters.Get(cluster.DefaultClusterID); cl != nil && cl.RuleGroups != nil {
			if _, exists := cl.RuleGroups[name]; exists {
				return fmt.Errorf("name %q is already used by a split-rule group", name)
			}
		}
	}
	return nil
}

func (s *Server) isExitGroup(name string) bool {
	if !exit.ValidName(name) {
		return false
	}
	_, err := exit.GetGroup(s.P.ExitGroupsFile(), name)
	return err == nil
}

func (s *Server) isRuleGroup(name string) bool {
	cl := s.Clusters.Get(cluster.DefaultClusterID)
	if cl == nil || cl.RuleGroups == nil {
		return false
	}
	_, ok := cl.RuleGroups[name]
	return ok
}

type exitGroupView struct {
	Name    string   `json:"name"`
	Members []string `json:"members"`
	Active  string   `json:"active,omitempty"`
}

func (s *Server) readLiveExitGroupActive() map[string]string {
	cl := s.Clusters.Get(cluster.DefaultClusterID)
	if cl == nil {
		return nil
	}
	gw, err := s.getSpec(cl.Gateway)
	if err != nil {
		return nil
	}
	st, err := s.instance(gw).Running()
	if err != nil || st == nil {
		return nil
	}
	out, err := s.sshRun(gw, "sudo cat "+gateway.ExitGroupStatusPath+" 2>/dev/null || true")
	if err != nil || out == "" {
		return nil
	}
	var active map[string]string
	if err := json.Unmarshal([]byte(out), &active); err != nil {
		return nil
	}
	return active
}

func (s *Server) handleExitGroupList(w http.ResponseWriter, r *http.Request) {
	groups, err := exit.LoadGroups(s.P.ExitGroupsFile())
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	active := s.readLiveExitGroupActive()
	out := make([]exitGroupView, 0, len(groups))
	for _, g := range groups {
		out = append(out, exitGroupView{
			Name:    g.Name,
			Members: append([]string(nil), g.Members...),
			Active:  active[g.Name],
		})
	}
	writeJSON(w, 200, map[string]any{"groups": out})
}

func (s *Server) handleExitGroupSet(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req struct {
		Members []string `json:"members"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	s.routeMu.Lock()
	defer s.routeMu.Unlock()
	if err := s.checkTargetNamespace("exit-group", name); err != nil {
		writeErr(w, 400, err)
		return
	}
	g := exit.Group{Name: name, Members: req.Members}
	exitsDir := filepath.Join(s.P.Home, "exits")
	if err := exit.ValidateGroup(exitsDir, g); err != nil {
		writeErr(w, 400, err)
		return
	}
	prev, prevErr := exit.GetGroup(s.P.ExitGroupsFile(), name)
	if err := exit.SaveGroup(s.P.ExitGroupsFile(), exitsDir, g); err != nil {
		writeErr(w, 500, err)
		return
	}
	if cl := s.Clusters.Get(cluster.DefaultClusterID); cl != nil && s.clusterReferencesTarget(cl, name) && s.shouldPushClusterConfig(cluster.DefaultClusterID) {
		if err := s.pushGatewayConfig(cluster.DefaultClusterID); err != nil {
			writeErr(w, 500, rollbackRoute("exit group", err, func() error {
				if errors.Is(prevErr, os.ErrNotExist) {
					return exit.RemoveGroup(s.P.ExitGroupsFile(), name)
				}
				return exit.SaveGroup(s.P.ExitGroupsFile(), exitsDir, *prev)
			}, func() error { return s.pushGatewayConfig(cluster.DefaultClusterID) }))
			return
		}
	}
	writeJSON(w, 200, exitGroupView{Name: g.Name, Members: g.Members})
}

func (s *Server) handleExitGroupRemove(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	s.routeMu.Lock()
	defer s.routeMu.Unlock()
	if cl := s.Clusters.Get(cluster.DefaultClusterID); cl != nil {
		if refs, hasLegacy := targetReferences(cl, name); len(refs) > 0 {
			if hasLegacy {
				writeErr(w, 409, fmt.Errorf("exit group %q is in use by %s; move active routes and clear legacy global rules with `pvm route legacy clear -y` first", name, strings.Join(refs, ", ")))
			} else {
				writeErr(w, 409, fmt.Errorf("exit group %q is in use by %s; move those routes first", name, strings.Join(refs, ", ")))
			}
			return
		}
	}
	if err := exit.RemoveGroup(s.P.ExitGroupsFile(), name); err != nil {
		writeErr(w, 404, err)
		return
	}
	writeJSON(w, 200, map[string]any{"removed": name})
}

func (s *Server) clusterReferencesTarget(cl *cluster.Cluster, name string) bool {
	refs, _ := targetReferences(cl, name)
	return len(refs) > 0
}

func targetReferences(cl *cluster.Cluster, name string) ([]string, bool) {
	var refs []string
	hasLegacy := false
	if cl.DefaultExit == name {
		refs = append(refs, "cluster default route")
	}
	for vmName, via := range cl.VMExits {
		if via == name {
			refs = append(refs, "vm "+vmName)
		}
	}
	for gName, rs := range cl.RuleGroups {
		for _, r := range rs {
			if r.Action == rules.Proxy && r.Exit == name {
				refs = append(refs, "rule group "+gName)
				break
			}
		}
	}
	for _, r := range cl.Rules {
		if r.Action == rules.Proxy && r.Exit == name {
			refs = append(refs, fmt.Sprintf("legacy global rule %s %s", r.Type, r.Pattern))
			hasLegacy = true
		}
	}
	sort.Strings(refs)
	return refs, hasLegacy
}

func (s *Server) validateGroupRule(req routeRuleRequest) (rules.Rule, error) {
	rule := rules.Rule{Type: rules.Type(req.Type), Pattern: req.Pattern, Action: rules.Action(req.Action), Exit: req.Via, DNS: req.DNS}
	if rule.Type == rules.Any && rule.Pattern == "" {
		rule.Pattern = "*"
	}
	switch rule.Action {
	case rules.Direct:
		rule.Exit, rule.DNS = "", ""
	case rules.Proxy:
		rule.DNS = ""
		if err := s.checkRuleExit(rule.Exit); err != nil {
			return rule, err
		}
	case rules.Internal:
		rule.Exit = ""
		if rule.Type != rules.DomainSuffix && rule.Type != rules.DomainPrefix && rule.Type != rules.DomainKeyword {
			return rule, fmt.Errorf("internal rules need a domain match type")
		}
	default:
		return rule, fmt.Errorf("unknown action %q", rule.Action)
	}
	if _, err := rules.NewGroupEngine([]rules.Rule{rule}, nil); err != nil {
		return rule, err
	}
	return rule, nil
}

func (s *Server) handleRouteGroupCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	s.routeMu.Lock()
	defer s.routeMu.Unlock()
	if err := s.checkTargetNamespace("rule-group", req.Name); err != nil {
		writeErr(w, 400, err)
		return
	}
	if _, err := s.Clusters.Ensure(cluster.DefaultClusterID); err != nil {
		writeErr(w, 500, err)
		return
	}
	if err := s.Clusters.CreateRuleGroup(cluster.DefaultClusterID, req.Name); err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, 201, map[string]any{"name": req.Name, "rules": []rules.Rule{}})
}

func (s *Server) handleRouteGroupSet(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req struct {
		Rules []routeRuleRequest `json:"rules"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	s.routeMu.Lock()
	defer s.routeMu.Unlock()
	if err := s.checkTargetNamespace("rule-group", name); err != nil {
		writeErr(w, 400, err)
		return
	}
	compiled := make([]rules.Rule, 0, len(req.Rules))
	for _, rr := range req.Rules {
		rule, err := s.validateGroupRule(rr)
		if err != nil {
			writeErr(w, 400, err)
			return
		}
		compiled = append(compiled, rule)
	}
	if _, err := s.Clusters.Ensure(cluster.DefaultClusterID); err != nil {
		writeErr(w, 500, err)
		return
	}
	previous := s.Clusters.Get(cluster.DefaultClusterID)
	prevRules, existed := previous.RuleGroups[name]
	if err := s.Clusters.SetRuleGroup(cluster.DefaultClusterID, name, compiled); err != nil {
		writeErr(w, 500, err)
		return
	}
	if s.shouldPushClusterConfig(cluster.DefaultClusterID) {
		if err := s.pushGatewayConfig(cluster.DefaultClusterID); err != nil {
			writeErr(w, 500, rollbackRoute("rule group", err, func() error {
				if !existed {
					return s.Clusters.RemoveRuleGroup(cluster.DefaultClusterID, name)
				}
				return s.Clusters.SetRuleGroup(cluster.DefaultClusterID, name, prevRules)
			}, func() error { return s.pushGatewayConfig(cluster.DefaultClusterID) }))
			return
		}
	}
	writeJSON(w, 200, map[string]any{"name": name, "rules": compiled})
}

func (s *Server) handleRouteGroupRemove(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	s.routeMu.Lock()
	defer s.routeMu.Unlock()
	cl := s.Clusters.Get(cluster.DefaultClusterID)
	if cl == nil {
		writeErr(w, 404, fmt.Errorf("rule group %q not found", name))
		return
	}
	if refs, hasLegacy := targetReferences(cl, name); len(refs) > 0 {
		if hasLegacy {
			writeErr(w, 409, fmt.Errorf("rule group %q is in use by %s; move active routes and clear legacy global rules with `pvm route legacy clear -y` first", name, strings.Join(refs, ", ")))
		} else {
			writeErr(w, 409, fmt.Errorf("rule group %q is in use by %s; move those routes first", name, strings.Join(refs, ", ")))
		}
		return
	}
	prevRules, existed := cl.RuleGroups[name]
	if !existed {
		writeErr(w, 404, fmt.Errorf("rule group %q not found", name))
		return
	}
	if err := s.Clusters.RemoveRuleGroup(cluster.DefaultClusterID, name); err != nil {
		writeErr(w, 404, err)
		return
	}
	if s.shouldPushClusterConfig(cluster.DefaultClusterID) {
		if err := s.pushGatewayConfig(cluster.DefaultClusterID); err != nil {
			writeErr(w, 500, rollbackRoute("rule group removal", err, func() error {
				return s.Clusters.SetRuleGroup(cluster.DefaultClusterID, name, prevRules)
			}, func() error { return s.pushGatewayConfig(cluster.DefaultClusterID) }))
			return
		}
	}
	writeJSON(w, 200, map[string]any{"removed": name})
}

func (s *Server) handleRouteGroupAddRule(w http.ResponseWriter, r *http.Request) {
	group := r.PathValue("name")
	var req struct {
		routeRuleRequest
		At *int `json:"at,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	s.routeMu.Lock()
	defer s.routeMu.Unlock()
	rule, err := s.validateGroupRule(req.routeRuleRequest)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	previous := s.Clusters.Get(cluster.DefaultClusterID)
	if previous == nil || previous.RuleGroups == nil {
		writeErr(w, 404, fmt.Errorf("rule group %q not found", group))
		return
	}
	prevRules, ok := previous.RuleGroups[group]
	if !ok {
		writeErr(w, 404, fmt.Errorf("rule group %q not found", group))
		return
	}
	at := -1
	if req.At != nil {
		at = *req.At
	}
	idx, err := s.Clusters.AddGroupRule(cluster.DefaultClusterID, group, rule, at)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	if s.shouldPushClusterConfig(cluster.DefaultClusterID) {
		if err := s.pushGatewayConfig(cluster.DefaultClusterID); err != nil {
			writeErr(w, 500, rollbackRoute("rule group add", err, func() error {
				return s.Clusters.SetRuleGroup(cluster.DefaultClusterID, group, prevRules)
			}, func() error { return s.pushGatewayConfig(cluster.DefaultClusterID) }))
			return
		}
	}
	writeJSON(w, 201, map[string]any{"group": group, "index": idx, "rule": rule})
}

func (s *Server) handleRouteGroupMoveRule(w http.ResponseWriter, r *http.Request) {
	group := r.PathValue("name")
	var req struct {
		From int `json:"from"`
		To   int `json:"to"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	s.routeMu.Lock()
	defer s.routeMu.Unlock()
	previous := s.Clusters.Get(cluster.DefaultClusterID)
	if previous == nil {
		writeErr(w, 404, fmt.Errorf("rule group %q not found", group))
		return
	}
	prevRules, ok := previous.RuleGroups[group]
	if !ok {
		writeErr(w, 404, fmt.Errorf("rule group %q not found", group))
		return
	}
	if err := s.Clusters.MoveGroupRule(cluster.DefaultClusterID, group, req.From, req.To); err != nil {
		writeErr(w, 400, err)
		return
	}
	if s.shouldPushClusterConfig(cluster.DefaultClusterID) {
		if err := s.pushGatewayConfig(cluster.DefaultClusterID); err != nil {
			writeErr(w, 500, rollbackRoute("rule group move", err, func() error {
				return s.Clusters.SetRuleGroup(cluster.DefaultClusterID, group, prevRules)
			}, func() error { return s.pushGatewayConfig(cluster.DefaultClusterID) }))
			return
		}
	}
	writeJSON(w, 200, map[string]any{"group": group, "from": req.From, "to": req.To})
}

func (s *Server) handleRouteGroupRemoveRule(w http.ResponseWriter, r *http.Request) {
	group := r.PathValue("name")
	idx, err := strconv.Atoi(r.PathValue("index"))
	if err != nil {
		writeErr(w, 400, fmt.Errorf("bad index"))
		return
	}
	s.routeMu.Lock()
	defer s.routeMu.Unlock()
	previous := s.Clusters.Get(cluster.DefaultClusterID)
	if previous == nil {
		writeErr(w, 404, fmt.Errorf("rule group %q not found", group))
		return
	}
	prevRules, ok := previous.RuleGroups[group]
	if !ok {
		writeErr(w, 404, fmt.Errorf("rule group %q not found", group))
		return
	}
	if err := s.Clusters.RemoveGroupRule(cluster.DefaultClusterID, group, idx); err != nil {
		writeErr(w, 404, err)
		return
	}
	if s.shouldPushClusterConfig(cluster.DefaultClusterID) {
		if err := s.pushGatewayConfig(cluster.DefaultClusterID); err != nil {
			writeErr(w, 500, rollbackRoute("rule group remove", err, func() error {
				return s.Clusters.SetRuleGroup(cluster.DefaultClusterID, group, prevRules)
			}, func() error { return s.pushGatewayConfig(cluster.DefaultClusterID) }))
			return
		}
	}
	writeJSON(w, 200, map[string]any{"group": group, "removed": idx})
}

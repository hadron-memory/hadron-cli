package api

import "regexp"

// TaskEndConditionUnmet is the refusal `finishAgentTask` answers while a stated
// end condition does not hold (hadron-server#5971, cor:agt:050:08).
const TaskEndConditionUnmet = "TASK_END_CONDITION_UNMET"

// endConditionNameRE keeps only upper-case enum-shaped names, so a value the
// server (or something in front of it) put in extensions.conditions can never
// carry a control character or free text into a terminal or an agent's context.
var endConditionNameRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,39}$`)

// UnmetEndConditions returns extensions.conditions of a TASK_END_CONDITION_UNMET
// refusal: the names of the stated conditions that do not hold, and nothing
// else (the refusal names no seat, slot, head or worker by design). ok is false
// for any other error. A malformed or absent list gives an empty one, never nil.
func UnmetEndConditions(err error) (conditions []string, ok bool) {
	for _, e := range graphQLErrors(err) {
		if e == nil || extensionCode(e) != TaskEndConditionUnmet {
			continue
		}
		conditions = []string{}
		list, _ := e.Extensions["conditions"].([]any)
		for _, v := range list {
			if name, isString := v.(string); isString && endConditionNameRE.MatchString(name) {
				conditions = append(conditions, name)
			}
		}
		return conditions, true
	}
	return nil, false
}

// EndConditionDetails is the curated reader for the JSON error envelope: the
// code and the unmet conditions, nothing else the server sent. Nil for any
// other error.
func EndConditionDetails(err error) map[string]any {
	conditions, ok := UnmetEndConditions(err)
	if !ok {
		return nil
	}
	return map[string]any{"code": TaskEndConditionUnmet, "conditions": conditions}
}

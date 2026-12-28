package kube

import "strings"

// Condition is one of a pod's conditions.
type Condition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

// Unplaced says why no machine takes a pod, from its conditions, in words
// that lead to what can be done; "" for one that has a machine. Such a pod
// is only Pending otherwise, as one is whose image is still fetched.
func Unplaced(conditions []Condition) string {
	for _, c := range conditions {
		if c.Type != "PodScheduled" || c.Status != "False" || c.Message == "" {
			continue
		}
		// The scheduler goes on with why it moves no other pod away.
		why, _, _ := strings.Cut(c.Message, " preemption:")
		why = strings.TrimSpace(why)
		if strings.Contains(why, "Insufficient memory") {
			return "no machine has as much memory free as it asks for (resources: memory in its stack), beside what the other apps asked for. It starts once it asks for less, another app is stopped, or a machine has more. Kubernetes says: " + why
		}
		return "no machine takes it: " + why
	}
	return ""
}

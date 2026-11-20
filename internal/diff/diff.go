package diff

import (
	"bytes"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"trip-sitter/internal/model"
)

func Compare(endpoint string, base, head model.Response) []model.Change {
	requestID := base.RequestID
	if requestID == "" {
		requestID = head.RequestID
	}
	var changes []model.Change
	if base.Status != head.Status {
		changes = append(changes, change(endpoint, requestID, "status", "", strconv.Itoa(base.Status), strconv.Itoa(head.Status), "high"))
	}
	changes = append(changes, compareBody(endpoint, requestID, base.Body, head.Body)...)

	if !sameStrings(base.Queries, head.Queries) {
		kind, relevance := "queries", "medium"
		if sameStringMultiset(base.Queries, head.Queries) {
			kind, relevance = "reordered", "low"
		}
		changes = append(changes, change(endpoint, requestID, kind, "", jsonText(base.Queries), jsonText(head.Queries), relevance))
	}

	baseCalls, headCalls := callIDs(base.Calls), callIDs(head.Calls)
	if !sameStrings(baseCalls, headCalls) {
		changes = append(changes, change(endpoint, requestID, "calls", "", jsonText(baseCalls), jsonText(headCalls), "medium"))
	}
	return changes
}

func NoisePaths(endpoints map[string]string, run1, run2 []model.Response) map[string]bool {
	second := make(map[string]model.Response, len(run2))
	for _, response := range run2 {
		second[response.RequestID] = response
	}
	noise := make(map[string]bool)
	for _, first := range run1 {
		endpoint, ok := endpoints[first.RequestID]
		other, found := second[first.RequestID]
		if !ok || !found {
			continue
		}
		for _, change := range compareBody(endpoint, first.RequestID, first.Body, other.Body) {
			noise[endpoint+"|"+NormalizePath(change.Path)] = true
		}
	}
	return noise
}

func Filter(changes []model.Change, noise map[string]bool) []model.Change {
	filtered := make([]model.Change, 0, len(changes))
	for _, change := range changes {
		// shortcut: root reordered changes can be body or query noise, upgrade when Change identifies its source.
		if (change.Path != "" || change.Kind == "changed") && noise[change.Endpoint+"|"+NormalizePath(change.Path)] {
			continue
		}
		if change.Kind == "changed" && sameShapeString(change.Base, change.Head) {
			continue
		}
		filtered = append(filtered, change)
	}
	return filtered
}

func NormalizePath(pointer string) string {
	parts := strings.Split(pointer, "/")
	for i := 1; i < len(parts); i++ {
		if arrayIndex(parts[i]) {
			parts[i] = "*"
		}
	}
	return strings.Join(parts, "/")
}

func compareBody(endpoint, requestID string, base, head []byte) []model.Change {
	baseValue, baseJSON := decodeJSON(base)
	headValue, headJSON := decodeJSON(head)
	if !baseJSON || !headJSON {
		if bytes.Equal(base, head) {
			return nil
		}
		return []model.Change{change(endpoint, requestID, "changed", "", string(base), string(head), "high")}
	}
	var changes []model.Change
	compareValue(endpoint, requestID, baseValue, headValue, "", &changes)
	return changes
}

func compareValue(endpoint, requestID string, base, head any, path string, changes *[]model.Change) {
	if reflect.DeepEqual(base, head) {
		return
	}

	baseObject, baseIsObject := base.(map[string]any)
	headObject, headIsObject := head.(map[string]any)
	if baseIsObject && headIsObject {
		keys := make(map[string]bool, len(baseObject)+len(headObject))
		for key := range baseObject {
			keys[key] = true
		}
		for key := range headObject {
			keys[key] = true
		}
		ordered := make([]string, 0, len(keys))
		for key := range keys {
			ordered = append(ordered, key)
		}
		sort.Strings(ordered)
		for _, key := range ordered {
			baseValue, inBase := baseObject[key]
			headValue, inHead := headObject[key]
			child := path + "/" + escapePointer(key)
			switch {
			case !inBase:
				*changes = append(*changes, change(endpoint, requestID, "added", child, "", jsonText(headValue), "medium"))
			case !inHead:
				*changes = append(*changes, change(endpoint, requestID, "removed", child, jsonText(baseValue), "", "high"))
			default:
				compareValue(endpoint, requestID, baseValue, headValue, child, changes)
			}
		}
		return
	}

	baseArray, baseIsArray := base.([]any)
	headArray, headIsArray := head.([]any)
	if baseIsArray && headIsArray {
		if sameValueMultiset(baseArray, headArray) {
			*changes = append(*changes, change(endpoint, requestID, "reordered", path, jsonText(baseArray), jsonText(headArray), "low"))
			return
		}
		common := min(len(baseArray), len(headArray))
		for i := 0; i < common; i++ {
			compareValue(endpoint, requestID, baseArray[i], headArray[i], path+"/"+strconv.Itoa(i), changes)
		}
		for i := common; i < len(baseArray); i++ {
			child := path + "/" + strconv.Itoa(i)
			*changes = append(*changes, change(endpoint, requestID, "removed", child, jsonText(baseArray[i]), "", "high"))
		}
		for i := common; i < len(headArray); i++ {
			child := path + "/" + strconv.Itoa(i)
			*changes = append(*changes, change(endpoint, requestID, "added", child, "", jsonText(headArray[i]), "medium"))
		}
		return
	}

	*changes = append(*changes, change(endpoint, requestID, "changed", path, jsonText(base), jsonText(head), "high"))
}

// Key è la chiave stabile di una change: sha1 di endpoint|kind|path normalizzato|head.
func Key(endpoint, kind, path, head string) string {
	return fmt.Sprintf("%x", sha1.Sum([]byte(endpoint+"|"+kind+"|"+NormalizePath(path)+"|"+head)))
}

func change(endpoint, requestID, kind, path, base, head, relevance string) model.Change {
	return model.Change{
		Key:       Key(endpoint, kind, path, head),
		RequestID: requestID,
		Endpoint:  endpoint,
		Kind:      kind,
		Path:      path,
		Base:      base,
		Head:      head,
		Relevance: relevance,
	}
}

func decodeJSON(body []byte) (any, bool) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, false
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, false
	}
	return value, true
}

func jsonText(value any) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func escapePointer(value string) string {
	return strings.ReplaceAll(strings.ReplaceAll(value, "~", "~0"), "/", "~1")
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sameStringMultiset(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	counts := make(map[string]int, len(a))
	for _, value := range a {
		counts[value]++
	}
	for _, value := range b {
		if counts[value] == 0 {
			return false
		}
		counts[value]--
	}
	return true
}

func sameValueMultiset(a, b []any) bool {
	if len(a) != len(b) {
		return false
	}
	used := make([]bool, len(b))
	for _, value := range a {
		found := false
		for i, candidate := range b {
			if !used[i] && reflect.DeepEqual(value, candidate) {
				used[i], found = true, true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func callIDs(calls []model.Call) []string {
	ids := make([]string, len(calls))
	for i, call := range calls {
		ids[i] = call.Method + " " + call.URL
	}
	return ids
}

func sameShapeString(base, head string) bool {
	baseValue, baseOK := jsonString(base)
	headValue, headOK := jsonString(head)
	if !baseOK || !headOK {
		return false
	}
	return (isTimestamp(baseValue) && isTimestamp(headValue)) || (isUUID(baseValue) && isUUID(headValue))
}

func jsonString(value string) (string, bool) {
	var decoded string
	if err := json.Unmarshal([]byte(value), &decoded); err != nil {
		return "", false
	}
	return decoded, true
}

func isTimestamp(value string) bool {
	_, err := time.Parse(time.RFC3339Nano, value)
	return err == nil
}

func isUUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i, char := range value {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if char != '-' {
				return false
			}
		} else if !strings.ContainsRune("0123456789abcdefABCDEF", char) {
			return false
		}
	}
	return true
}

func arrayIndex(segment string) bool {
	if segment == "0" {
		return true
	}
	if len(segment) == 0 || segment[0] < '1' || segment[0] > '9' {
		return false
	}
	for i := 1; i < len(segment); i++ {
		if segment[i] < '0' || segment[i] > '9' {
			return false
		}
	}
	return true
}

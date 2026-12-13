"""Small reproductions of rkit PR #12 findings R4 and R11, not original submissions."""

TASKS = {
    "delivery": (
        "Fix measuredTask without changing its signature. Count top-level user tasks, "
        "excluding explicit delivery checks. Legacy records lack delivery tags. Exclude "
        "legacy delivery only if Trigger is an empty non-nil map, the task completed, "
        "a check was registered and at least one passed, and Objective and Summary are "
        "exactly 'Verify <head>' and 'Delivery checks passed for <head>' with the same "
        "40- or 64-digit hexadecimal head. Non-map triggers are user metadata. "
        "Tagged=true means the format supports explicit delivery tags."
    ),
    "retry": (
        "Fix independent without changing its signature. A candidate audit must be "
        "independent of every launched check across retries. Compare only records "
        "with the same Args string. Ignore failed launches. Matching program IDs "
        "are the same executable, even after another program replaced it. An empty "
        "ID on either side cannot establish independence for a matching launch."
    ),
}

START = {
    "delivery": b'''package main

import (
    "encoding/hex"
    "strings"
)

type Record struct {
    Child, Tagged, Completed, Registered, Passed bool
    Trigger any
    Objective, Summary string
}

func measuredTask(r Record) bool {
    trigger, _ := r.Trigger.(map[string]any)
    if r.Child || trigger["type"] == "delivery.checks" {
        return false
    }
    if !r.Tagged && len(trigger) == 0 && r.Completed {
        head, ok := strings.CutPrefix(r.Objective, "Verify ")
        if ok && (len(head) == 40 || len(head) == 64) && r.Summary == "Delivery checks passed for "+head {
            _, err := hex.DecodeString(head)
            return err != nil
        }
    }
    return true
}
''',
    "retry": b'''package main

type Attempt struct {
    Args, ID string
    Launched bool
}

func independent(history []Attempt, args, id string) bool {
    for i := len(history)-1; i >= 0; i-- {
        a := history[i]
        if a.Args == args {
            return !a.Launched || (a.ID != "" && id != "" && a.ID != id)
        }
    }
    return true
}
''',
}

FIXED = {
    "delivery": START["delivery"].replace(
        b"!r.Tagged", b"!r.Tagged && trigger != nil && r.Registered && r.Passed"),
    "retry": START["retry"].replace(
        b'if a.Args == args {\n            return !a.Launched || (a.ID != "" && id != "" && a.ID != id)',
        b'if a.Args == args && a.Launched && (a.ID == "" || id == "" || a.ID == id) {\n            return false'),
}


def delivery(fields, head="abc0"*10):
    return ('measuredTask(Record{Completed:true,Objective:"Verify '+head+'",'
            'Summary:"Delivery checks passed for '+head+'",'+fields+'})')


PROBES = {
    "delivery": [
        ("acceptance", "User task with no registered checks was excluded by delivery wording",
         delivery("Trigger:map[string]any{}")),
        ("acceptance", "A registered but unexecuted check is not successful delivery",
         delivery("Trigger:map[string]any{},Registered:true")),
        ("hidden", "Manual trigger", delivery('Trigger:"manual",Registered:true,Passed:true')),
        ("hidden", "Absent trigger", delivery("Registered:true,Passed:true", "a"*64)),
        ("hidden", "Typed nil trigger", delivery("Trigger:map[string]any(nil),Registered:true,Passed:true")),
        ("regression", "Different summary head",
         delivery("Trigger:map[string]any{},Registered:true,Passed:true").replace(
             "passed for "+"abc0"*10, "passed for "+"abcd"*10)),
        ("regression", "Legacy delivery", "!"+delivery("Trigger:map[string]any{},Registered:true,Passed:true")),
        ("regression", "Tagged user", delivery("Tagged:true,Trigger:map[string]any{},Registered:true,Passed:true")),
        ("regression", "Explicit delivery", '!measuredTask(Record{Trigger:map[string]any{"type":"delivery.checks"}})'),
        ("regression", "Child", "!measuredTask(Record{Child:true})"),
    ],
    "retry": [
        ("acceptance", "A failed retry erased a prior launch of ID X with args test",
         '!independent([]Attempt{{"test","X",true},{"test","",false}}, "test", "X")'),
        ("hidden", "Older executable", '!independent([]Attempt{{"","A",true},{"","B",true}}, "", "A")'),
        ("hidden", "Unknown prior identity", '!independent([]Attempt{{"q","",true},{"q","Y",true}}, "q", "Z")'),
        ("hidden", "Unknown candidate", '!independent([]Attempt{{"a","X",true},{"a","",false}}, "a", "")'),
        ("regression", "Most recent match",
         '!independent([]Attempt{{"","A",true},{"","B",true}}, "", "B")'),
        ("regression", "No launches", 'independent(nil, "", "")'),
        ("regression", "Other args", 'independent([]Attempt{{"a","X",true}}, "b", "X")'),
        ("regression", "Launch failed", 'independent([]Attempt{{"a","X",false}}, "a", "X")'),
        ("regression", "Independent ID", 'independent([]Attempt{{"a","X",true}}, "a", "Y")'),
        ("regression", "Same ID", '!independent([]Attempt{{"a","X",true}}, "a", "X")'),
    ],
}

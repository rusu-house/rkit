"""Reduced cases from public rkit commits b3f8f20, fd0f30a and 0ca92ec."""
from pathlib import Path
import json

HERE = Path(__file__).resolve().parent
TASKS = {
    "fences": "Fix skipExamples. A fenced Markdown example in a quote ends on leaving "
              "that quote. A deeper quote's fence must not close an outer fence. "
              "Erase examples including delimiters, preserving all other lines, "
              "including any unmatched top-level fence and following text.",
    "stats": "Implement smallDiff. Accept 1–8 nonempty paths and at most 200 added "
             "plus deleted lines in total. Fields are decimal nonnegative counts "
             "separated by tabs then path. A path can contain tabs or LF. "
             "Allow a missing final NUL. Reject missing, malformed or binary counts.",
    "team": "Refactor DefaultReviewTeam and ReviewTeam so each call loads config "
            "exactly once. Preserve selection behavior, ordering and errors, using "
            "resolveConfigured to resolve seats. Do not change config.go.",
}


def source(case):
    return (HERE / (case + ".go.txt")).read_bytes()


def files(case):
    result = {"solution.go": source(case), "go.mod": b"module task\n\ngo 1.22\n"}
    if case == "team":
        result["config.go"] = source("config")
    return result


def oracle(case, hidden):
    if case == "fences":
        samples = [
            (["> ~~~", "> code", "finding", "> ~~~", "> ~~~"], [2]),
            (["~~~", "item", "~~~", "real"], [3]),
            (["~~~", "> ~~~", "example", "~~~", "real"], [4]),
            (["> > ~~~", ">> data", "> outer", "real"], [2, 3]),
            (["~~~", "real"], [0, 1]),
            (["> - ~~~go", "> test", "> ~~~~", "keep"], [3]),
            (["~~~~", "~~~", "text", "~~~~", "keep"], [4]),
        ]
        statements = []
        expected = []
        for lines, keep in samples[2:] if hidden else samples[:2]:
            # Encoding quoted input as Go strings avoids injecting source.
            statements.append("{a:=[]string{" + ",".join(map(json.dumps, lines))
                              + "}; skipExamples(a); b,_:=json.Marshal(a);fmt.Println(string(b))}")
            expected.append(json.dumps([line if i in keep else "" for i, line in enumerate(lines)],
                                       separators=(",", ":")).replace(">", r"\u003e"))
        extra = '; "encoding/json"'
    elif case == "stats":
        samples = [
            ("1\t1\tfoo\x00", True),
            ("201\t0\tbar\x00", False),
            ("1\t1\tpath\tgo\n", True),
            ("199\t0\tpath\x000\t1\tb\x00", True),
            ("0\t0\ta\x00"*8, True),
            ("0\t0\ta\x00"*9, False),
            ("-\t-\tfile\x00", False),
            ("1\t1\t\x00", False),
            ("1\t1\tabc\x00198\t1\tb\x00", False),
            ("1\tfile", False), ("-1\t1\tx", False), ("", False),
            ("1"*24+"\t0\tx", False)]
        subset = samples[2:] if hidden else samples[:2]
        statements = ["fmt.Println(smallDiff([]byte("+json.dumps(s)+")))" for s, _ in subset]
        expected = [str(v).lower() for _, v in subset]
        extra = ""
    else:
        # cfg mode, call, expected seat order (or error), injected fault
        samples = [
            ("one-or-all", "DefaultReviewTeam(true)", "a", ""),
            ("all", "ReviewTeam(nil,false)", "ab", ""),
            ("one-or-all", "DefaultReviewTeam(false)", "ab", ""),
            ("all", "DefaultReviewTeam(true)", "ab", ""),
            ("all", 'ReviewTeam([]string{"b"},false)', "error", ""),
            ("one-or-all", 'ReviewTeam([]string{"b"},false)', "b", ""),
            ("one-or-all", 'ReviewTeam([]string{"auto"},false)', "ab", ""),
            ("one-or-all", 'ReviewTeam([]string{"auto"},true)', "a", ""),
            ("one-or-all", 'ReviewTeam([]string{"x"},true)', "error", ""),
            ("one-or-all", "DefaultReviewTeam(false)", "error", 'loadErr=errors.New("load")'),
            ("one-or-all", "DefaultReviewTeam(true)", "error", 'resolveErr=errors.New("resolve")')]
        statements, expected = [], []
        for mode, call, result, fault in samples[2:] if hidden else samples[:2]:
            statements.append('{ reads=0; loadErr=nil; resolveErr=nil; config=object{"review_selection":"'
                              + mode+'","seats":[]object{{"kind":"a"},{"kind":"b"}}};'+fault
                              + '; t,e:='+call+'; if e!=nil {fmt.Print("error")} else {for _,s:=range t {'
                              + 'fmt.Print(s["kind"])}};fmt.Println(reads) }')
            expected.append(result+"1")
        extra = '; "errors"' if hidden else ""
    return ('package main\nimport ("fmt"'+extra+')\nfunc main(){\n'
            + '\n'.join(statements)+'\n}\n').encode(), ("\n".join(expected)+"\n").encode()

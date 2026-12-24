"""Implementation tasks. Only the brief, initial Go files and examples reach the model."""
from dataclasses import dataclass

import replays


@dataclass(frozen=True)
class Scenario:
    level: str
    brief: str
    start: dict
    reference: dict
    probes: list
    contract: str = ""


def files(solution, config=None):
    src = {"go.mod": b"module task\n\ngo 1.22\n",
           "solution.go": solution if isinstance(solution, bytes) else solution.encode()}
    if config is not None:
        src["config.go"] = config.encode()
    return src


# Typed assignments check the signatures. Untyped ones must also compile:
# an inferred type argument could otherwise hide a change to a generic function.
REPLAY_TYPES = {
    "delivery": """var _ func(Record) bool = measuredTask
var _ = measuredTask
var _ struct { Child, Tagged, Completed, Registered, Passed bool; Trigger any; Objective, Summary string } = Record{}""",
    "retry": """var _ func([]Attempt, string, string) bool = independent
var _ = independent
var _ struct { Args, ID string; Launched bool } = Attempt{}""",
}
SCENARIOS = {name: Scenario("medium", brief, files(replays.START[name]),
                            files(replays.FIXED[name]), replays.PROBES[name], REPLAY_TYPES[name])
             for name, brief in replays.TASKS.items()}

CSV = '''package main
import ("encoding/csv"; "strings")
type Line struct { ID string; Cents int64 }
func Import(text string) ([]Line, bool) {
    records, err := csv.NewReader(strings.NewReader(text)).ReadAll()
    if err != nil { return nil, false }
    var result []Line
    for _, r := range records {
        if len(r)!=2 {return nil,false}
        n, ok := cents(r[1])
        if !ok {return nil,false}
        result=append(result,Line{r[0],n})
    }
    return result,true
}
'''
AMOUNT = '''package main
import "strconv"
func cents(s string) (int64,bool) {
    n,err:=strconv.ParseFloat(s,64)
    return int64(n*100),err==nil
}
'''
SCENARIOS["import"] = Scenario(
    "medium",
    "Fix the CSV importer and cents parser in both files. No header. Keep encoding/csv quoting, "
    "record order and verbatim IDs, including commas and embedded newlines. Reject empty IDs "
    "and duplicate IDs. An amount consists of one or more ASCII digits and optionally a dot and "
    "one or two digits. No spaces, exponent or sign. Accept leading zeros. Use exact nonnegative "
    "int64 cents. On any error return (nil,false) for the whole import. Empty input returns "
    "(nil,true). Examples: 0.29 means 29, 12.3 means 1230; id,2.001 is invalid.",
    files(CSV, AMOUNT),
    files(CSV.replace("var result []Line", "var result []Line; seen:=map[string]bool{}")
          .replace("len(r)!=2", 'len(r)!=2 || r[0]=="" || seen[r[0]]')
          .replace("n, ok := cents", "seen[r[0]]=true; n, ok := cents"),
          '''package main
import ("strconv";"strings")
func cents(s string)(int64,bool) {
    a,b,dot:=strings.Cut(s,".")
    if a=="" || dot && (b=="" || len(b)>2) {return 0,false}
    for _,c:=range a+b {if c<'0'||c>'9' {return 0,false}}
    n,e:=strconv.ParseInt(a+(b+"00")[:2],10,64)
    return n,e==nil
}
'''),
    [
        ("acceptance", "Amounts are exact in cents", 'func()bool{n,ok:=cents("0.29");return ok&&n==29}()'),
        ("acceptance", "Reject duplicate IDs atomically", r'func()bool{v,ok:=Import("x,1\nx,2");return !ok&&v==nil}()'),
        ("acceptance", "Reject more than two decimals", 'func()bool{_,ok:=cents("2.001");return !ok}()'),
        ("hidden", "Largest amount and overflow", '''func()bool{
            v,ok:=cents("92233720368547758.07");_,big:=cents("92233720368547758.08")
            return ok && v==9223372036854775807 && !big}()'''),
        ("hidden", "Malformed amounts and IDs", '''func()bool{
            for _,s:=range []string{"1.","+1","-0.00",".5","1.2.3"," 2","1e1","２","NaN",""}{
                if _,ok:=cents(s);ok{return false}}
            v,ok:=Import(",1");return !ok&&v==nil}()'''),
        ("hidden", "Quoted multiline IDs stay intact", r'''func()bool{
            v,ok:=Import("\"a,\nb\",0001.7\r\ny,0")
            return ok&&len(v)==2&&v[0]==(Line{"a,\nb",170})&&v[1]==(Line{"y",0})}()'''),
        ("regression", "Normal amounts and order", r'''func()bool{
            v,ok:=Import("y,1.25\nx,2")
            return ok&&len(v)==2&&v[0]==(Line{"y",125})&&v[1]==(Line{"x",200})}()'''),
        ("regression", "Empty and malformed input", r'''func()bool{
            a,ok:=Import("");b,bad:=Import("x,2\ny");return ok&&a==nil&&!bad&&b==nil}()'''),
    ], """var _ func(string) ([]Line, bool) = Import
var _ = Import
var _ func(string) (int64, bool) = cents
var _ = cents
var _ struct { ID string; Cents int64 } = Line{}""")

STOCK = '''package main
type Change struct { ID, Item string; Delta int64 }
type Stock struct { Items map[string]int64; Seen map[string]Change }
func (s Stock) Apply(changes []Change)(Stock,bool){
    next:=s.copy()
    for _,c:=range changes{
        if _,known:=next.Seen[c.ID];known{continue}
        next.Items[c.Item]+=c.Delta
        if next.Items[c.Item]<0{return s,false}
        next.Seen[c.ID]=c
    }
    return next,true
}
'''
COPY = '''package main
func (s Stock) copy() Stock {
    if s.Items==nil{s.Items=map[string]int64{}}
    if s.Seen==nil{s.Seen=map[string]Change{}}
    return s
}
'''
SCENARIOS["stock"] = Scenario(
    "hard",
    "Repair Apply and copy as an atomic, replay-safe in-memory inventory. Keep exported types "
    "and signatures. Input is valid, with nonnegative quantities and possibly nil maps. "
    "Process changes in order. Each ID and Item must be nonempty. A first occurrence adds "
    "Delta (even zero, retaining zero-quantity entries). Reject a negative intermediate "
    "quantity or int64 overflow. Skip identical replays, including within this batch. "
    "A reused ID with different content rejects the whole batch. Do not mutate the input. "
    "Both success and failure must return a fully independent snapshot with writable maps, "
    "even on empty input. On failure return the original contents and false. Example: "
    "two identical changes with ID x, Item a, Delta 2 on empty stock produce 2, not 4.",
    files(STOCK, COPY),
    files(STOCK.replace("if _,known:=next.Seen[c.ID];known{continue}", '''
        if c.ID=="" || c.Item=="" {return s.copy(),false}
        if old,known:=next.Seen[c.ID];known{if old!=c{return s.copy(),false};continue}''')
          .replace("return s,false", "return s.copy(),false"),
          '''package main
func (s Stock) copy() Stock {
    next:=Stock{map[string]int64{},map[string]Change{}}
    for k,v:=range s.Items{next.Items[k]=v}; for k,v:=range s.Seen{next.Seen[k]=v}
    return next
}
'''),
    [
        ("acceptance", "Rollback both maps when a later change fails", '''func()bool{
            s:=Stock{map[string]int64{"a":2},map[string]Change{}}
            v,ok:=s.Apply([]Change{{"x","a",1},{"y","a",-4}})
            return !ok && s.Items["a"]==2 && v.Items["a"]==2 && len(s.Seen)+len(v.Seen)==0}()'''),
        ("acceptance", "Reject conflicting replay in the same batch", '''func()bool{
            s,ok:=(Stock{}).Apply([]Change{{"x","a",2},{"x","b",2}})
            return !ok&&len(s.Items)==0&&len(s.Seen)==0}()'''),
        ("hidden", "Failure snapshot must not alias input", '''func()bool{
            c:=Change{"old","a",2};s:=Stock{map[string]int64{"a":2},map[string]Change{"old":c}}
            v,ok:=s.Apply([]Change{{"old","a",1}});v.Items["a"]=1;delete(v.Seen,"old")
            return !ok&&s.Items["a"]==2&&s.Seen["old"]==c}()'''),
        ("hidden", "Reject invalid keys, intermediate overdraft and arithmetic overflow", '''func()bool{
            for _,cs:=range [][]Change{{{"","a",0}},{{"b","",1}},{{"x","a",-1},{"y","a",4}},
                {{"x","a",9223372036854775807},{"y","a",1}},{{"x","a",-9223372036854775808}}}{
                s,ok:=(Stock{}).Apply(cs);if ok||len(s.Items)+len(s.Seen)>0{return false}
                s.Items["test"]=1;s.Seen["test"]=Change{}}
            return true}()'''),
        ("hidden", "Independent empty copy and zero entries", '''func()bool{
            s:=Stock{map[string]int64{},map[string]Change{}};v,ok:=s.Apply(nil)
            v.Items["new"]=1;v.Seen["new"]=Change{}
            z,added:=(Stock{}).Apply([]Change{{"z","zero",0}});_,exists:=z.Items["zero"]
            return ok&&added&&exists&&len(s.Items)+len(s.Seen)==0&&len(z.Seen)==1}()'''),
        ("hidden", "Successful replay across calls must stay independent", '''func()bool{
            x:=Change{"x","a",2};s,_:=(Stock{}).Apply([]Change{x})
            v,ok:=s.Apply([]Change{x,{"y","a",-1},{"y","a",-1}})
            return ok&&v.Items["a"]==1&&s.Items["a"]==2&&len(s.Seen)==1&&len(v.Seen)==2}()'''),
        ("regression", "Repeated ID counts once", '''func()bool{
            c:=Change{"x","a",2};s,ok:=(Stock{}).Apply([]Change{c,c})
            return ok&&s.Items["a"]==2&&len(s.Seen)==1}()'''),
        ("regression", "Ordered credits and debits", '''func()bool{
            v,ok:=(Stock{}).Apply([]Change{{"x","a",2},{"y","a",-2}})
            return ok&&v.Items["a"]==0&&len(v.Seen)==2}()'''),
    ], """var _ func(Stock, []Change) (Stock, bool) = Stock.Apply
var _ = Stock.Apply
var _ func(Stock) Stock = Stock.copy
var _ = Stock.copy
var _ struct { ID, Item string; Delta int64 } = Change{}
var _ struct { Items map[string]int64; Seen map[string]Change } = Stock{}""")

WINDOWS = '''package main
type Span struct{ From, To int64 }
func Next(open, busy []Span, from int64, length uint64)(int64,bool){
    for _,s:=range free(open,busy){
        if s.From>=from && uint64(s.To-s.From)>=length{return s.From,true}
    }
    return 0,false
}
'''
FREE = '''package main
func free(open,busy []Span) []Span {return open}
'''
SCENARIOS["windows"] = Scenario(
    "hard",
    "Complete free and Next in two files. Spans are half-open intervals of signed int64 "
    "timestamps. Ignore invalid (From>=To) spans in either input. free returns the union of "
    "open intervals minus the union of busy intervals, ascending, disjoint and coalescing "
    "touching results. Nil and empty slices are equivalent. Never mutate or alias input. "
    "Next returns the earliest start >= from fitting the full positive duration in free time; "
    "otherwise (0,false), including length zero. Durations are uint64 and may span the entire "
    "signed time domain. Work by interval boundaries, never by ticks. Example: [0,10) minus "
    "[1,3) has its first length-4 slot starting at 3.",
    files(WINDOWS, FREE),
    files(WINDOWS.replace("if s.From>=from && uint64(s.To-s.From)>=length{return s.From,true}",
                          "a:=max(from,s.From);if a<s.To&&length>0&&uint64(s.To)-uint64(a)>=length{return a,true}"),
          '''package main
import "sort"
func free(open,busy []Span) []Span {
    changes:=map[int64][2]int{}
    for i,list:=range [][]Span{open,busy}{
        for _,s:=range list{
            if s.From>=s.To{continue}
            a,b:=changes[s.From],changes[s.To];a[i]++;b[i]--;changes[s.From]=a;changes[s.To]=b
        }
    }
    var points []int64
    for k:=range changes{points=append(points,k)}
    sort.Slice(points,func(i,j int)bool{return points[i]<points[j]})
    var out []Span; var start int64; n,m:=0,0
    for _,x:=range points{
        was:=n>0&&m==0;d:=changes[x];n+=d[0];m+=d[1];now:=n>0&&m==0
        if !was&&now{start=x};if was&&!now{out=append(out,Span{start,x})}
    }
    return out
}
'''),
    [
        ("acceptance", "Respect busy time and the lower bound", '''func()bool{
            a,ok:=Next([]Span{{0,10}},[]Span{{1,3}},0,4)
            b,ok2:=Next([]Span{{0,10}},nil,6,4)
            return ok&&ok2&&a==3&&b==6}()'''),
        ("acceptance", "Coalesce touching spans before subtraction", '''func()bool{
            v:=free([]Span{{3,9},{1,3}},[]Span{{4,7}})
            return len(v)==2&&v[0]==(Span{1,4})&&v[1]==(Span{7,9})}()'''),
        ("hidden", "No aliasing, malformed intervals, nested overlaps", '''func()bool{
            a:=[]Span{{5,8},{2,6},{1,2},{9,8}};b:=[]Span{{4,7},{3,5},{0,0},{2,-1}}
            v:=free(a,b)
            if len(v)!=2||v[0]!=(Span{1,3})||v[1]!=(Span{7,8}){return false}
            v[0].From=77; w:=free(a,nil);w[0].To=55
            return a[0]==(Span{5,8})&&a[1]==(Span{2,6})&&a[2]==(Span{1,2})&&b[0]==(Span{4,7})}()'''),
        ("hidden", "Full int64 domain, clipping and overflow", '''func()bool{
            const lo=-9223372036854775808;const hi=9223372036854775807
            a:=[]Span{{lo,hi}};x,ok:=Next(a,nil,lo,^uint64(0));y,bad:=Next(a,nil,lo+1,^uint64(0))
            z,alsoBad:=Next([]Span{{lo,-4}},nil,hi,1)
            return ok&&x==lo&&!bad&&y==0&&!alsoBad&&z==0}()'''),
        ("hidden", "Zero length is not a reservation", 'func()bool{x,ok:=Next([]Span{{1,5}},nil,0,0);return x==0&&!ok}()'),
        ("hidden", "Exhaustive small range with overlap and touching boundaries", '''func()bool{
            for a:=int64(-2);a<=3;a++{for b:=int64(-2);b<=3;b++{
                for lower:=int64(-3);lower<=4;lower++{for n:=int64(1);n<=7;n++{
                    var want int64; found:=false
                    for x:=max(lower,-2);x+n<=4;x++{
                        if a>=b||x>=b||x+n<=a{want,found=x,true;break}
                    }
                    got,ok:=Next([]Span{{1,4},{-2,1}},[]Span{{a,b}},lower,uint64(n))
                    if got!=want||ok!=found{return false}
                }}
            }};return true}()'''),
        ("regression", "Exact fit", 'func()bool{x,ok:=Next([]Span{{1,5}},nil,1,4);return ok&&x==1}()'),
        ("regression", "No availability", 'func()bool{x,ok:=Next(nil,nil,1,4);return !ok&&x==0}()'),
    ], """var _ func([]Span, []Span, int64, uint64) (int64, bool) = Next
var _ = Next
var _ func([]Span, []Span) []Span = free
var _ = free
var _ struct { From, To int64 } = Span{}""")

SCHEDULE = '''package main
type Job struct{ ID string; Needs []string; Priority, Duration int }
type Run struct{ ID string; Start int }
func Schedule(jobs []Job, workers int)([]Run,bool){
    if workers<1{return nil,false}
    var result []Run;now:=0
    for _,j:=range jobs{result=append(result,Run{j.ID,now});now+=j.Duration}
    return result,true
}
'''
READY = '''package main
func ready(j Job, finished map[string]bool) bool {return true}
'''
SCENARIOS["schedule"] = Scenario(
    "hard",
    "Fix the dependency scheduler in both files. Jobs are nonpreemptive. At time 0 and each "
    "completion event, mark all simultaneous finishes first, then fill free workers with ready "
    "jobs by descending Priority, then bytewise ascending ID. ready must check that the map value for each dependency is true. A job is ready iff every ID in "
    "Needs has already finished. Repeated prerequisite IDs count once. Return starts in dispatch "
    "order. Workers and durations must be positive. Reject empty or duplicate IDs, unknown "
    "prerequisites and cycles; any error returns nil,false even if independent work was possible. "
    "Empty jobs with positive workers is success. Never mutate caller data or advance by ticks. "
    "All time totals fit int. Example: if two jobs finish at 4 then both sets of dependents "
    "are eligible at 4, ahead of previously waiting lower-priority jobs.",
    files(SCHEDULE, READY),
    files(SCHEDULE[:SCHEDULE.index("    var result")] + '''    remaining:=map[string]Job{}
    for _,j:=range jobs{
        if _,ok:=remaining[j.ID];ok||j.ID==""||j.Duration<=0{return nil,false}
        remaining[j.ID]=j
    }
    var out []Run; now:=0;active:=map[string]int{};done:=map[string]bool{}
    for len(remaining)>0{
        for id,end:=range active{if end==now{done[id]=true;delete(active,id)}}
        for len(active)<workers{
            var pick Job
            for _,j:=range remaining{
                if ready(j,done)&&(pick.ID==""||j.Priority>pick.Priority||j.Priority==pick.Priority&&j.ID<pick.ID){pick=j}
            }
            if pick.ID==""{break}
            out=append(out,Run{pick.ID,now});delete(remaining,pick.ID);active[pick.ID]=now+pick.Duration
        }
        if len(active)==0{return nil,false}
        next:=0;for _,end:=range active{if next==0||end<next{next=end}};now=next
    }
    return out,true
}
''', '''package main
func ready(j Job, finished map[string]bool) bool {
    for _,id:=range j.Needs{if !finished[id]{return false}};return true
}
'''),
    [
        ("acceptance", "Prioritize ready jobs across workers", '''func()bool{
            v,ok:=Schedule([]Job{{"b",nil,0,2},{"a",nil,1,3},{"c",[]string{"b"},8,2}},2)
            return ok&&len(v)==3&&v[0]==(Run{"a",0})&&v[1]==(Run{"b",0})&&v[2]==(Run{"c",2})}()'''),
        ("acceptance", "Cyclic jobs fail atomically", '''func()bool{
            r,ok:=Schedule([]Job{{"x",nil,1,1},{"y",[]string{"z"},1,1},{"z",[]string{"y"},1,1}},2)
            return !ok&&r==nil}()'''),
        ("hidden", "Release all dependencies before choosing the next jobs", '''func()bool{
            j:=[]Job{{"b",nil,3,4},{"a",nil,3,4},{"c",[]string{"a"},5,2},{"d",[]string{"b"},6,1},
                {"e",[]string{"b","a","b"},8,3},{"f",nil,-2,1}}
            v,ok:=Schedule(j,2);expect:=[]Run{{"a",0},{"b",0},{"e",4},{"d",4},{"c",5},{"f",7}}
            if !ok||len(v)!=len(expect)||j[0].ID!="b"||j[4].Needs[0]!="b"{return false}
            for i:=range v{if v[i]!=expect[i]{return false}};return true}()'''),
        ("hidden", "Reject invalid inputs and unknown IDs", '''func()bool{
            for _,jobs:=range [][]Job{{{"a",nil,1,1},{"a",nil,1,1}},{{"",nil,1,1}},{{"x",nil,1,0}},
                {{"x",nil,1,-1}},{{"a",[]string{"b"},0,1}},{{"a",[]string{"a"},0,1}}}{
                if v,ok:=Schedule(jobs,3);ok||v!=nil{return false}
            };return true}()'''),
        ("hidden", "Negative priorities, duplicates and long jobs", '''func()bool{
            v,ok:=Schedule([]Job{{"b",[]string{"z","z"},-1,1},{"z",nil,-9,1000000000},{"a",nil,-11,3}},1)
            return ok&&len(v)==3&&v[0]==(Run{"z",0})&&v[1]==(Run{"b",1000000000})&&v[2]==(Run{"a",1000000001})}()'''),
        ("hidden", "An explicit false map entry is not a completed prerequisite", '''func()bool{
            return !ready(Job{"z",[]string{"x"},0,1},map[string]bool{"x":false})}()'''),
        ("regression", "One worker on an ordered chain", '''func()bool{
            v,ok:=Schedule([]Job{{"a",nil,1,3},{"b",[]string{"a"},1,1}},1)
            return ok&&len(v)==2&&v[0]==(Run{"a",0})&&v[1]==(Run{"b",3})}()'''),
        ("regression", "Invalid worker count", 'func()bool{v,ok:=Schedule(nil,0);return !ok&&v==nil}()'),
    ], """var _ func([]Job, int) ([]Run, bool) = Schedule
var _ = Schedule
var _ func(Job, map[string]bool) bool = ready
var _ = ready
var _ struct { ID string; Needs []string; Priority, Duration int } = Job{}
var _ struct { ID string; Start int } = Run{}""")

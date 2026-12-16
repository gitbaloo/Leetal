// Package trace describes a recorded run of a program: one Step per executed
// line, each with the full call stack and every reachable data structure.
//
// The Python and C# tracers emit this format as one JSON object per line, so a
// run that is cut short by a timeout still yields the steps up to that point.
package trace

// Value is either a plain value (Text) or a reference to an Object (Ref).
type Value struct {
	Type string `json:"t,omitempty"`
	Text string `json:"v,omitempty"`
	Ref  int    `json:"r,omitempty"`
}

// Kind is the general shape of an Object.
type Kind string

const (
	List   Kind = "list"
	Map    Kind = "map"
	Set    Kind = "set"
	Struct Kind = "object"
)

// Field is a named value: a variable or an object's member.
type Field struct {
	Name  string `json:"n"`
	Value Value  `json:"v"`
}

// Pair is one entry of a Map.
type Pair struct {
	Key   Value `json:"k"`
	Value Value `json:"v"`
}

// Object is a data structure on the heap. ID is stable for the whole run.
type Object struct {
	ID     int     `json:"id"`
	Kind   Kind    `json:"k"`
	Type   string  `json:"t"`
	Items  []Value `json:"items,omitempty"`
	Pairs  []Pair  `json:"pairs,omitempty"`
	Fields []Field `json:"fields,omitempty"`
	// More counts elements left out because the structure is very large.
	More int `json:"more,omitempty"`
}

// Frame is one active function call. ID is unique per call.
type Frame struct {
	ID   int     `json:"id"`
	Func string  `json:"fn"`
	Line int     `json:"line"`
	Vars []Field `json:"vars"`
}

// Event says why a Step was recorded.
type Event string

const (
	Line   Event = "line"   // about to run Step.Line
	Call   Event = "call"   // just entered a function
	Return Event = "return" // about to leave a function
	End    Event = "end"    // the program finished
	Raise  Event = "raise"  // an exception was thrown
)

// Step is the state of the program at one moment.
type Step struct {
	Event  Event    `json:"ev"`
	Line   int      `json:"line"`
	Stack  []Frame  `json:"stack"` // outermost call first
	Heap   []Object `json:"heap"`
	Return *Value   `json:"ret,omitempty"`
	// Output is everything printed up to this moment.
	Output string `json:"-"`

	index map[int]*Object
}

// Object looks up a heap object, returning nil if it does not exist.
func (s *Step) Object(id int) *Object {
	if s == nil || id == 0 {
		return nil
	}
	if s.index == nil {
		s.index = make(map[int]*Object, len(s.Heap))
		for i := range s.Heap {
			s.index[s.Heap[i].ID] = &s.Heap[i]
		}
	}
	return s.index[id]
}

// Top returns the innermost call, or nil before anything ran.
func (s *Step) Top() *Frame {
	if s == nil || len(s.Stack) == 0 {
		return nil
	}
	return &s.Stack[len(s.Stack)-1]
}

// Problem is a compile error, an uncaught exception, or a run that was stopped.
type Problem struct {
	Line    int    `json:"line"` // 1-based, 0 if not tied to a line
	Message string `json:"msg"`
}

// Trace is a complete recorded run.
type Trace struct {
	Steps    []Step
	Output   string
	Problems []Problem
	// Notice explains a run that is incomplete but not wrong, such as hitting
	// the step limit.
	Notice string
}

// CaseResult is the outcome of one exercise test.
type CaseResult struct {
	Index  int    `json:"i"`
	Pass   bool   `json:"ok"`
	Got    string `json:"got"`
	Want   string `json:"want"`
	Error  string `json:"err"`
	Output string `json:"out"`
}

// Report is the outcome of checking an exercise.
type Report struct {
	Cases    []CaseResult
	Problems []Problem
}

// Passed reports whether every one of n tests ran and passed.
func (r *Report) Passed(n int) bool {
	if r == nil || len(r.Problems) > 0 || len(r.Cases) != n || n == 0 {
		return false
	}
	for _, c := range r.Cases {
		if !c.Pass {
			return false
		}
	}
	return true
}

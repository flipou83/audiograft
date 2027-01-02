package media

// The long pieces of work (a whole film read, glued or compared) all go through Share. When other computers help this
// one, it is there that one of them is chosen; and when the films are on hard disks, it is there that they take turns.

// Work describes one piece of work, in terms another computer can follow.
type Work struct {
	Name  string // glue | proof | align | aligned | sound | video | slow (the steps the page shows)
	Do    string // which function does it (see RunWork in the engine)
	In    []string
	Out   string // the file it writes ("" = none)
	Args  any    // what the function needs, as JSON
	Reply any    // where the answer goes (a pointer)
	Cores float64
	Big   bool   // it reads or writes whole films as fast as the drives can: one at a time on hard disks
	Chip  bool   // for a graphics chip
	Video *Video // the picture to read, when Chip
	Same  bool   // the answer depends on the version of ffmpeg or mkvmerge
	Local bool   // always on this computer (it only takes its turn on the disks)
	Care  bool   // of a film of the library, not of one being made
	Only  bool   // for another computer, or not at all (ErrNobody)
	Tell  func(Told)
	Stop  func() bool
}

// Told is how far a piece of work is. Tell may panic: that is how "Cancel" stops it.
type Told struct {
	P        float64 `json:"p"`
	Rate     *Rate   `json:"rate,omitempty"`
	Sound    float64 `json:"sound,omitempty"`
	ChipFree bool    `json:"chip_free,omitempty"`
	Wait     bool    `json:"-"` // not started yet: it waits for its turn
}

// ErrNobody: the work was for another computer only, and none can do it now.
var ErrNobody error = nobody{}

type nobody struct{}

func (nobody) Error() string { return "no other computer for it" }

// Share is set by the engine. here does the work on this computer.
var Share func(w Work, here func()) error

// share runs here unless another computer has done the work. nobody: see Work.Only.
func share(w Work, here func()) error {
	if Share == nil {
		if w.Only {
			return ErrNobody
		}
		here()
		return nil
	}
	return Share(w, here)
}

// ShareWork is share for the other packages.
func ShareWork(w Work, here func()) error { return share(w, here) }

// toTold turns a plain progress into the one of Work.
func toTold(cb Progress) func(Told) {
	if cb == nil {
		return nil
	}
	return func(t Told) { cb(t.P) }
}

// What the functions below receive on the other computer.
type (
	ProofArgs struct {
		Path string
		Info *Info
	}
	SameArgs struct{ Codec, A, B string }
	SameBack struct {
		Same, OK bool
		Units    int
	}
	CutArgs struct {
		Path    string
		Asks    []CutAsk
		Seconds float64
		Dur     float64
	}
	CheckArgs struct {
		Path                  string
		Info                  *Info
		Quiet, Front, Refusal bool
		Audio                 []int
	}
)

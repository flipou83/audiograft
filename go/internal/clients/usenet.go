package clients

import "time"

// UsenetClient is a program that downloads from Usenet. The words are those of SABnzbd, the first one Audiograft knew.
type UsenetClient interface {
	Kind() string // sabnzbd | nzbget
	Address() string
	Version() (string, error)
	Settings() (map[string]any, error)
	Troubles() ([]Trouble, error)
	Speed() (float64, error) // MB/s received now
	Downloading() bool
	FreeGB() (*float64, error)
	Full(failure string) (free float64, full bool)
	Folders() (unfinished, finished string, err error)
	Categories() ([]string, error)
	StartsAgain() (bool, error)
	RefusedTypes() ([]string, error)
	NewsServers() ([]NewsServer, error)

	AddURL(link, category, name string) (string, error)
	AddNZB(nzb []byte, category, name string) (string, error)
	FindByName(same func(string) bool, since float64, timeout time.Duration) (string, error)
	FetchProblem(name string) string
	Status(id string) (JobStatus, error)
	Jobs(category string) ([]Job, error)
	AllJobs(only string) ([]Job, error)
	SetPriority(id string, prio int) error
	Pause() error
	Resume() error
	ResumeJob(id string) error
	Delete(id string) error
}

// UsenetKinds are the programs that download from Usenet.
var UsenetKinds = []string{"sabnzbd", "nzbget"}

// NewUsenet is the client of a program ("" = SABnzbd). SABnzbd wants its key, NZBGet a name and a password.
func NewUsenet(kind, u, key, user, password string) UsenetClient {
	if kind == "nzbget" {
		return NewNZBGet(u, user, password)
	}
	return NewSAB(u, key)
}

func (s *SAB) Kind() string    { return "sabnzbd" }
func (s *SAB) Address() string { return s.Base }

//go:build cgo

package engine

// The lists that can be proposed: public lists of MDBList kept up to date by their authors (snoak, garycrawfordgc, hdlists).
// n is about how many titles they held when they were chosen; the real number is counted before anything is added.

type bookList struct {
	owner, slug, name, sort string // sort: what tells it from another list of the same name ("Popular", "New"...)
	n                       int
	show                    bool
}

type bookGroup struct {
	id, title string
	lists     []bookList
}

func films(owner, name, sort, slug string, n int) bookList {
	return bookList{owner: owner, slug: slug, name: name, sort: sort, n: n}
}

func shows(owner, name, sort, slug string, n int) bookList {
	return bookList{owner: owner, slug: slug, name: name, sort: sort, n: n, show: true}
}

const (
	bySnoak = "snoak"
	byGary  = "garycrawfordgc"
	byHD    = "hdlists"
)

var listBook = []bookGroup{
	{"genres", "Genres", []bookList{
		films(bySnoak, "Action", "Popular", "action-movies", 200), films(bySnoak, "Comedy", "Popular", "comedy-movies", 200), films(bySnoak, "Drama", "Popular", "drama-movies", 200),
		films(bySnoak, "Horror", "Popular", "horror-movies", 200), films(bySnoak, "Science fiction", "Popular", "science-fiction-movies", 200), films(bySnoak, "Thriller", "Popular", "thriller-movies", 200),
		films(bySnoak, "Romance", "Popular", "popular-romance-movies", 200), films(byHD, "Romantic comedy", "Best rated", "romantic-comedies-rotten-tomatoes-top-rated", 199), films(byGary, "Crime", "Popular", "crime", 400),
		films(byHD, "Mystery", "Best rated", "latest-hd-mystery-movies-top-rated-from-1980-to-today", 1838), films(byHD, "Fantasy", "Best rated", "best-fantasy-movies-of-all-time", 120), films(byGary, "War", "Popular", "war", 196),
		films(byGary, "History", "Popular", "history", 382), films(bySnoak, "Documentary", "Popular", "popular-documentary-movies", 200), films(bySnoak, "Animation", "Popular", "popular-animated-movies", 200),
		films(bySnoak, "Kids", "Trending", "trending-kids-movies", 200), films(byHD, "Family", "Best rated", "latest-hd-family-movies-top-rated-from-1980-to-today", 1054), films(bySnoak, "Anime", "Trending", "trending-anime-movies", 200),
		films(bySnoak, "Korean", "Popular", "popular-kdrama-movies", 200),
		shows(bySnoak, "Action", "Popular", "action-shows", 200), shows(bySnoak, "Comedy", "Popular", "comedy-shows", 200), shows(bySnoak, "Drama", "Popular", "drama-shows", 200), shows(bySnoak, "Horror", "Popular", "horror-shows", 200),
		shows(bySnoak, "Science fiction", "Popular", "science-fiction-shows", 200), shows(bySnoak, "Thriller", "Popular", "thriller-shows", 200), shows(bySnoak, "Romance", "Popular", "popular-romance-shows", 200), shows(byGary, "Crime", "Popular", "crime-shows", 500),
		shows(bySnoak, "Documentary", "Popular", "popular-documentary-shows", 200), shows(bySnoak, "Animation", "Popular", "popular-animated-shows", 200), shows(bySnoak, "Miniseries", "Popular", "popular-miniseries", 200),
		shows(bySnoak, "Reality", "Popular", "top-reality-shows", 200), shows(bySnoak, "Anime", "Trending", "trending-anime-shows", 200), shows(bySnoak, "Korean", "Popular", "popular-kdrama-shows", 200)}},
	{"new", "New releases", []bookList{
		films(bySnoak, "All genres", "New", "latest-movies-digital-release", 200), films(bySnoak, "Action", "New", "latest-action-movies", 200), films(bySnoak, "Comedy", "New", "latest-comedy-movies", 200), films(bySnoak, "Drama", "New", "latest-drama-movies", 500),
		films(bySnoak, "Horror", "New", "latest-horror-movies", 200), films(bySnoak, "Science fiction", "New", "latest-sci-fi-movies", 200), films(bySnoak, "Thriller", "New", "latest-thriller-movies", 200), films(bySnoak, "Romance", "New", "latest-romance-movies", 200),
		films(bySnoak, "Documentary", "New", "latest-documentary-movies", 200), films(bySnoak, "Animation", "New", "latest-animated-movies", 200), films(bySnoak, "Superheroes", "New", "superhero-movies", 200), films(bySnoak, "In theatres soon", "", "upcoming-movies", 96),
		shows(bySnoak, "All genres", "New", "latest-tv-shows", 200), shows(bySnoak, "Action", "New", "latest-action-tv-shows", 200), shows(bySnoak, "Comedy", "New", "latest-comedy-shows", 200), shows(bySnoak, "Drama", "New", "latest-drama-shows", 200),
		shows(bySnoak, "Horror", "New", "latest-horror-shows", 200), shows(bySnoak, "Science fiction", "New", "latest-sci-fi-shows", 200), shows(bySnoak, "Thriller", "New", "latest-thriller-shows", 200), shows(bySnoak, "Romance", "New", "latest-romance-shows", 200),
		shows(bySnoak, "Documentary", "New", "latest-documentary-tv-shows", 200), shows(bySnoak, "Animation", "New", "latest-animated-shows", 200), shows(bySnoak, "Miniseries", "New", "latest-miniseries", 200), shows(bySnoak, "Reality", "New", "latest-reality-shows", 200)}},
	{"decades", "Decades", []bookList{
		films(bySnoak, "1960s", "Popular", "popular-1960s-movies", 120), films(bySnoak, "1970s", "Popular", "popular-1970s-movies", 163), films(bySnoak, "1980s", "Popular", "top-1980s-movies", 221), films(bySnoak, "1990s", "Popular", "top-1990s-movies", 315),
		films(bySnoak, "2000s", "Popular", "top-2000s-movies", 421), films(bySnoak, "2010s", "Popular", "top-2010s-movies", 387), films(bySnoak, "2020s", "Popular", "top-2020s-movies", 199), films(byHD, "Nostalgia of the 80s and 90s", "", "nostalgiac-movies-from-the-80s-90s", 289)}},
	{"platforms", "Streaming platforms", []bookList{
		films(bySnoak, "Netflix", "Popular", "netflix-top-10-movies", 149), films(bySnoak, "Netflix", "New", "latest-netflix-movies", 200), films(bySnoak, "Prime Video", "Popular", "amazon-prime-top-10-shows", 200), films(bySnoak, "Prime Video", "New", "latest-amazon-prime-movies", 200),
		films(bySnoak, "Disney+", "Popular", "disney-plus-top-10-movies", 120), films(bySnoak, "Disney+", "New", "latest-disney-plus-movies", 200), films(bySnoak, "HBO Max", "Popular", "hbo-top-10-movies-2", 60), films(bySnoak, "HBO Max", "New", "latest-max-movies", 200),
		films(bySnoak, "Apple TV+", "Popular", "apple-tv-top-10-movies", 100), films(bySnoak, "Apple TV+", "New", "latest-apple-tv-plus-movies", 106), films(bySnoak, "Paramount+", "Popular", "paramount-plus-top-10-movies", 200), films(bySnoak, "Paramount+", "New", "latest-paramount-plus-movies", 193),
		films(bySnoak, "Crave", "New", "latest-crave-movies", 200), films(byGary, "Hulu", "Popular", "hulu-movies", 200), films(bySnoak, "Shudder", "New", "latest-shudder-movies", 200),
		shows(bySnoak, "Netflix", "Popular", "netflix-top-10-shows", 200), shows(bySnoak, "Netflix", "New", "latest-netflix-tv-shows", 200), shows(bySnoak, "Prime Video", "Popular", "amazon-prime-top-10-tv-shows", 200), shows(bySnoak, "Prime Video", "New", "latest-amazon-prime-tv-shows", 200),
		shows(bySnoak, "Disney+", "Popular", "disney-plus-top-10-tv-shows", 200), shows(bySnoak, "Disney+", "New", "latest-disney-plus-tv-shows", 200), shows(bySnoak, "HBO Max", "Popular", "hbo-top-10-tv-shows", 200), shows(bySnoak, "HBO Max", "New", "latest-max-tv-shows", 200),
		shows(bySnoak, "Apple TV+", "Popular", "apple-tv-top-10-tv-shows", 200), shows(bySnoak, "Apple TV+", "New", "latest-apple-tv-plus-tv-shows", 187), shows(bySnoak, "Paramount+", "Popular", "paramount-plus-top-10-tv-shows", 175), shows(bySnoak, "Paramount+", "New", "latest-paramount-plus-tv-shows", 200),
		shows(bySnoak, "Crave", "New", "latest-crave-shows", 200), shows(byGary, "Hulu", "Popular", "hulu-shows", 300), shows(byGary, "BBC", "Popular", "bbc-shows", 300), shows(byHD, "Discovery+", "", "discovery-original-tv-shows", 174)}},
	{"themes", "Themes and sagas", []bookList{
		films(byHD, "True stories", "", "based-on-or-inspired-by-a-true-story", 249), films(byHD, "Surprise endings", "", "crazy-plot-twists", 100), films(byHD, "Films that twist the mind", "", "mindfuck-movies", 285), films(byHD, "Heists", "", "best-heist-movies-of-all-time", 87),
		films(byHD, "Sports", "", "150-best-sports-movies-of-all-time", 148), films(byHD, "Space", "", "outer-space-space-exploration-movies", 132), films(byHD, "Parodies", "", "top-50-parody-movies-of-all-time", 50), films(byHD, "True crime", "Documentary", "true-crime-documentaries", 34),
		films(bySnoak, "Modern horror", "", "must-see-modern-horror", 189), films(bySnoak, "The scariest", "", "dreadits-top-50-scariest-movies-2026", 50), films(bySnoak, "Christmas", "Popular", "popular-christmas-movies", 500), films(byHD, "Halloween", "", "halloween-movies-the-best-of-all-time", 109),
		films(byHD, "Superheroes", "Best rated", "best-superhero-movies", 100), films(bySnoak, "Marvel", "", "mcu-movies", 42), films(byHD, "James Bond", "", "james-bond-movies", 27), films(byHD, "Godzilla", "", "best-ranked-godzilla-movies", 36), films(byHD, "Pixar", "", "pixar-movie-collection", 29),
		films(byHD, "DreamWorks", "", "dreamworks-movie-collection", 46), films(byHD, "Wes Anderson", "", "wes-anderson-movies", 15),
		shows(bySnoak, "Marvel", "", "mcu-shows", 18), shows(byGary, "British series", "", "channel-4-shows", 300), shows(byHD, "Originals of Disney+", "", "disney-original-series", 143)}},
	{"charts", "Rankings and trends", []bookList{
		films(bySnoak, "Top 250 of IMDb", "", "imdb-top-250-movies", 250), films(bySnoak, "Trending now", "", "trending-movies", 250), films(bySnoak, "Most seen today", "IMDb", "top-10-movies-of-the-day", 74), films(bySnoak, "Most seen today", "JustWatch", "todays-most-popular-movies-on-justwatch", 149),
		films(byHD, "100 % on Rotten Tomatoes", "", "100-on-rottentomatoes-com", 62), films(bySnoak, "Films of the year", "Popular", "popular-2026-movies", 200), films(byHD, "The worst films", "", "worst-movies-of-all-time", 98),
		shows(bySnoak, "Top 250 of IMDb", "", "imdb-top-250-shows", 244), shows(bySnoak, "Trending now", "", "trakt-s-trending-shows", 250), shows(bySnoak, "Most seen today", "IMDb", "top-10-shows-of-the-day", 100), shows(bySnoak, "Most seen today", "Rotten Tomatoes", "most-popular-shows-on-rotten-tomatoes", 100),
		shows(bySnoak, "Most seen this year", "", "most-popular-shows-on-television-stats-yearly", 200)}},
}

func (b bookList) id() string  { return b.owner + "/" + b.slug }
func (b bookList) url() string { return listHost + "/lists/" + b.id() + "/json" }

var listHost = "https://mdblist.com" // (another one in the tests)

func bookOf(id string) *bookList {
	for _, g := range listBook {
		for i := range g.lists {
			if g.lists[i].id() == id {
				return &g.lists[i]
			}
		}
	}
	return nil
}

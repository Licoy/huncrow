package gitx

// GraphEdgeKind specifies which vertical span of a commit row an edge covers.
type GraphEdgeKind uint8

const (
	// GraphPass spans the full row height from top to bottom.
	GraphPass GraphEdgeKind = iota
	// GraphTop spans from the top edge of the row to the commit node center.
	GraphTop
	// GraphBottom spans from the commit node center to the bottom edge of the row.
	GraphBottom
)

// GraphEdge is one line or curve segment painted within a commit graph row.
type GraphEdge struct {
	FromCol int
	ToCol   int
	Color   int
	Kind    GraphEdgeKind
}

// GraphRow holds the computed lane, color, and edges for one commit in a log.
type GraphRow struct {
	Lane    int
	Color   int
	IsMerge bool
	IsHead  bool
	MaxLane int
	Edges   []GraphEdge
}

type graphLane struct {
	hash  string
	color int
}

// BuildGraph computes topological lane assignments and continuous per-row edges
// for commits ordered as returned by Repo.Log.
//
// A parent opens a lane only when that commit appears later in the list. Search,
// author, date, and path filters omit intermediate commits but still report their
// real parent hashes; keeping a lane for every missing parent paints one
// permanent vertical line per row.
func BuildGraph(commits []LogCommit) []GraphRow {
	if len(commits) == 0 {
		return nil
	}
	later := make(map[string]int, len(commits))
	for i, c := range commits {
		if _, ok := later[c.Hash]; !ok {
			later[c.Hash] = i
		}
	}
	rows := make([]GraphRow, len(commits))
	var inLanes []graphLane
	nextColor := 0

	for i, c := range commits {
		// 1. Find all active incoming lanes waiting for c.Hash.
		var matches []int
		for col, l := range inLanes {
			if l.hash == c.Hash {
				matches = append(matches, col)
			}
		}

		var commitCol, commitColor int
		var edges []GraphEdge
		if len(matches) == 0 {
			// New branch tip or root in this view: pick leftmost empty slot or append.
			commitCol = -1
			for col, l := range inLanes {
				if l.hash == "" {
					commitCol = col
					break
				}
			}
			if commitCol < 0 {
				commitCol = len(inLanes)
			}
			commitColor = nextColor
			nextColor++
		} else {
			commitCol = matches[0]
			commitColor = inLanes[commitCol].color
			for _, m := range matches {
				edges = append(edges, GraphEdge{
					FromCol: m,
					ToCol:   commitCol,
					Color:   inLanes[m].color,
					Kind:    GraphTop,
				})
			}
		}

		// 2. Build the uncompacted next-row lanes and record bottom edges.
		nextLanes := make([]graphLane, max(len(inLanes), commitCol+1))
		copy(nextLanes, inLanes)
		for _, m := range matches {
			nextLanes[m] = graphLane{}
		}

		type pendingBottom struct {
			destOldCol int
			color      int
		}
		var bottoms []pendingBottom

		findExpected := func(hash string) int {
			for col, l := range nextLanes {
				if l.hash == hash {
					return col
				}
			}
			return -1
		}
		allocLane := func() int {
			for col, l := range nextLanes {
				if l.hash == "" {
					return col
				}
			}
			nextLanes = append(nextLanes, graphLane{})
			return len(nextLanes) - 1
		}

		for pi, parent := range c.Parents {
			if at, ok := later[parent]; !ok || at <= i {
				continue
			}
			if existing := findExpected(parent); existing >= 0 {
				edgeColor := commitColor
				if pi > 0 {
					edgeColor = nextLanes[existing].color
				}
				bottoms = append(bottoms, pendingBottom{destOldCol: existing, color: edgeColor})
				continue
			}
			if pi == 0 && nextLanes[commitCol].hash == "" {
				nextLanes[commitCol] = graphLane{hash: parent, color: commitColor}
				bottoms = append(bottoms, pendingBottom{destOldCol: commitCol, color: commitColor})
				continue
			}
			pCol := allocLane()
			pColor := nextColor
			nextColor++
			nextLanes[pCol] = graphLane{hash: parent, color: pColor}
			bottoms = append(bottoms, pendingBottom{destOldCol: pCol, color: pColor})
		}

		// 3. Compact empty lanes so active branches stay tight on the left.
		oldToNew := make([]int, len(nextLanes))
		compacted := make([]graphLane, 0, len(nextLanes))
		for oldCol, l := range nextLanes {
			if l.hash == "" {
				oldToNew[oldCol] = -1
				continue
			}
			oldToNew[oldCol] = len(compacted)
			compacted = append(compacted, l)
		}

		// 4. Emit pass-through edges for lanes that did not match c.Hash.
		for oldCol, l := range inLanes {
			if l.hash == "" || l.hash == c.Hash {
				continue
			}
			edges = append(edges, GraphEdge{
				FromCol: oldCol,
				ToCol:   oldToNew[oldCol],
				Color:   l.color,
				Kind:    GraphPass,
			})
		}

		// 5. Emit bottom-half edges using compacted target columns.
		for _, b := range bottoms {
			edges = append(edges, GraphEdge{
				FromCol: commitCol,
				ToCol:   oldToNew[b.destOldCol],
				Color:   b.color,
				Kind:    GraphBottom,
			})
		}

		maxLane := commitCol
		for _, e := range edges {
			if e.FromCol > maxLane {
				maxLane = e.FromCol
			}
			if e.ToCol > maxLane {
				maxLane = e.ToCol
			}
		}

		rows[i] = GraphRow{
			Lane:    commitCol,
			Color:   commitColor,
			IsMerge: len(c.Parents) > 1,
			IsHead:  c.IsHead,
			MaxLane: maxLane,
			Edges:   edges,
		}
		inLanes = compacted
	}
	return rows
}

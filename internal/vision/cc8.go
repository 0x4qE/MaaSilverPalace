package vision

import (
	"cmp"
	"slices"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
)

type Component struct {
	Area      int
	CentroidX float64
	CentroidY float64
	Box       contract.Rect
}

// CC8Workspace holds reusable scratch buffers for zero-allocation ConnectedComponents8Into calls
// on single-goroutine 60Hz hot paths.
type CC8Workspace struct {
	visited []uint8
	queue   []int
	out     []Component
}

// ConnectedComponents8 labels 8-connected foreground pixels (mask[i] != 0), filters by minArea,
// and returns components sorted descending by area.
func ConnectedComponents8(mask []uint8, w, h, minArea int) []Component {
	return ConnectedComponents8Into(nil, mask, w, h, minArea)
}

// ConnectedComponents8Into labels 8-connected foreground pixels (mask[i] != 0) reusing ws scratch
// buffers when non-nil, filters by minArea, and returns components sorted descending by area.
// When ws != nil, the returned slice aliases ws internal storage until the next call on ws.
func ConnectedComponents8Into(ws *CC8Workspace, mask []uint8, w, h, minArea int) []Component {
	n := w * h
	if w <= 0 || h <= 0 || len(mask) < n {
		return nil
	}
	var visited []uint8
	var queue []int
	var out []Component
	if ws != nil {
		if len(ws.visited) < n {
			ws.visited = make([]uint8, n)
		} else {
			clear(ws.visited[:n])
		}
		visited = ws.visited[:n]
		if cap(ws.queue) < 256 {
			ws.queue = make([]int, 0, 256)
		}
		queue = ws.queue[:0]
		out = ws.out[:0]
	} else {
		visited = make([]uint8, n)
		queue = make([]int, 0, 256)
	}

	minA := max(minArea, 1)
	for y := range h {
		rowOff := y * w
		for x := range w {
			start := rowOff + x
			if mask[start] == 0 || visited[start] != 0 {
				continue
			}
			visited[start] = 1
			queue = append(queue[:0], start)
			var sumX, sumY, area int
			minX, maxX := x, x
			minY, maxY := y, y

			for head := 0; head < len(queue); head++ {
				cur := queue[head]
				cy := cur / w
				cx := cur - cy*w
				area++
				sumX += cx
				sumY += cy
				if cx < minX {
					minX = cx
				}
				if cx > maxX {
					maxX = cx
				}
				if cy < minY {
					minY = cy
				}
				if cy > maxY {
					maxY = cy
				}

				for dy := -1; dy <= 1; dy++ {
					ny := cy + dy
					if ny < 0 || ny >= h {
						continue
					}
					nRow := ny * w
					for dx := -1; dx <= 1; dx++ {
						if dx == 0 && dy == 0 {
							continue
						}
						nx := cx + dx
						if nx < 0 || nx >= w {
							continue
						}
						nIdx := nRow + nx
						if mask[nIdx] != 0 && visited[nIdx] == 0 {
							visited[nIdx] = 1
							queue = append(queue, nIdx)
						}
					}
				}
			}

			if area >= minA {
				out = append(out, Component{
					Area:      area,
					CentroidX: float64(sumX) / float64(area),
					CentroidY: float64(sumY) / float64(area),
					Box:       contract.Rect{X: minX, Y: minY, W: maxX - minX + 1, H: maxY - minY + 1},
				})
			}
		}
	}
	slices.SortFunc(out, func(a, b Component) int {
		return cmp.Compare(b.Area, a.Area)
	})
	if ws != nil {
		ws.queue = queue[:0]
		ws.out = out
	}
	return out
}

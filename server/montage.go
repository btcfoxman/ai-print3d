package main

import (
	"fmt"
	"strings"
)

// The caller supplies one normalized JPEG per input, then the optional opening.
// All filter expressions are internal. No filenames or customer text enter the graph.
func montageFilter(count int, intro bool) string {
	const fps, seconds, overlap = 24, 5, 0.5
	var graph strings.Builder
	last := "shot0"
	for i := 0; i < count; i++ {
		// Compose one still at double resolution before animating. The foreground
		// fits even at maximum zoom, so group members at the edges stay visible.
		fmt.Fprintf(&graph, "[%d:v]split[back][photo];", i)
		graph.WriteString("[back]scale=180:320:force_original_aspect_ratio=increase,crop=180:320,gblur=sigma=12,eq=brightness=-0.14:saturation=0.72,scale=2160:3840,setsar=1[matte];")
		graph.WriteString("[photo]scale=2028:3604:force_original_aspect_ratio=decrease,setsar=1[front];")
		graph.WriteString("[matte][front]overlay=(W-w)/2:(H-h)/2:format=yuv444:shortest=1,")

		// Alternate an eased push and pull. Extra frames cover the dissolve,
		// keeping the finished duration exactly five seconds per photograph.
		frames := fps * seconds
		if i+1 < count {
			frames += fps * overlap
		}
		sign := "-"
		if i%2 == 1 {
			sign = "+"
		}
		fmt.Fprintf(&graph, "zoompan=z='1.03%s0.03*cos(PI*on/%d)':x='(iw-iw/zoom)/2':y='(ih-ih/zoom)/2':d=%d:s=1080x1920:fps=%d,setsar=1,format=yuv444p[shot%d];",
			sign, frames-1, frames, fps, i)
		if i > 0 {
			fmt.Fprintf(&graph, "[%s][shot%d]xfade=transition=fade:duration=%g:offset=%d[mix%d];", last, i, overlap, i*seconds, i)
			last = fmt.Sprintf("mix%d", i)
		}
	}
	if intro {
		fmt.Fprintf(&graph, "[%d:v]scale=1080:1920:force_original_aspect_ratio=decrease,pad=1080:1920:(ow-iw)/2:(oh-ih)/2:color=0x171a19,setsar=1,fps=%d,format=yuv444p,setpts=PTS-STARTPTS[intro];[intro][%s]concat=n=2:v=1:a=0,", count, fps, last)
	} else {
		fmt.Fprintf(&graph, "[%s]", last)
	}
	graph.WriteString("format=yuv420p[out]")
	return graph.String()
}

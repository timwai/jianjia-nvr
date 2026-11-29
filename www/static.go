package www

import "embed"

//go:embed video-rtc.js video-stream.js
var Static embed.FS

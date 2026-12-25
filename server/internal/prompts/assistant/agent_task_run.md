⏰ {{.Label}} ({{if .Once}}a follow-up you scheduled{{else if .Interval}}scheduled task, every {{.Every}}{{else}}scheduled task{{end}}){{if .Late}}
(It was due at {{.Due.Format "01-02 15:04"}}, when Persona was not running, so it is {{.Late}} late; check whether this run still makes sense.){{end}}{{if .Continued}}
(It is time again in this same Agent session: earlier runs are above. Check what changed since last time.){{end}}

{{.Prompt}}

package opener

import "os/exec"

func open(path string) error { return exec.Command("/usr/bin/open", path).Run() }

func show(path string) error { return exec.Command("/usr/bin/open", "-R", path).Run() }

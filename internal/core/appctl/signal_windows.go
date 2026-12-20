package appctl

func alive(int) bool { return false }

func terminate(int) error { return ErrUnsupported }

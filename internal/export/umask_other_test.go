//go:build !unix

package export

func setUmask(int) int { return 0 }

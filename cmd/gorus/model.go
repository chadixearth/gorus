package main

import (
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/chadixearth/gorus/internal/mem"
)

func modelCmd(fs *flag.FlagSet, args []string) error {
	use := fs.Bool("use", true, "make the pulled model the active embedder")
	pos := parse(fs, args)
	if len(pos) == 0 {
		return fmt.Errorf("model needs a subcommand: pull, use, list")
	}
	dir := filepath.Join(home(), "models")
	switch pos[0] {
	case "pull":
		if len(pos) != 2 {
			return fmt.Errorf("usage: gorus model pull <huggingface repo>, e.g. minishlab/potion-base-8M")
		}
		repo := pos[1]
		name := path.Base(repo)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		tmp, err := os.MkdirTemp(dir, ".pull-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		client := &http.Client{Timeout: 15 * time.Minute}
		for _, f := range []string{"tokenizer.json", "model.safetensors"} {
			url := "https://huggingface.co/" + repo + "/resolve/main/" + f
			fmt.Fprintf(os.Stderr, "downloading %s\n", url)
			if err := download(client, url, filepath.Join(tmp, f)); err != nil {
				return err
			}
		}
		out := filepath.Join(dir, name+".gmodel")
		if err := mem.ConvertModel2Vec(tmp, out); err != nil {
			return err
		}
		fi, _ := os.Stat(out)
		fmt.Printf("installed %s (%s)\n", out, human(fi.Size()))
		if !*use {
			return nil
		}
		return setEmbedder("model:" + name)
	case "use":
		if len(pos) != 2 {
			return fmt.Errorf("usage: gorus model use <hash | model:<name> | http>")
		}
		return setEmbedder(pos[1])
	case "list":
		fmt.Println("active:", embedderSpec())
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".gmodel") {
				info, _ := e.Info()
				fmt.Printf("  %s (%s)\n", strings.TrimSuffix(e.Name(), ".gmodel"), human(info.Size()))
			}
		}
		return nil
	}
	return fmt.Errorf("unknown model subcommand %q", pos[0])
}

func setEmbedder(spec string) error {
	e, err := embedderFor(spec)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(home(), 0o700); err != nil { // "model use" may be the first command ever run
		return err
	}
	if err := os.WriteFile(filepath.Join(home(), "embedder"), []byte(spec+"\n"), 0o600); err != nil {
		return err
	}
	fmt.Printf("active embedder: %s (%s)\n", spec, e.Name())
	return nil
}

func download(c *http.Client, url, dst string) error {
	resp, err := c.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

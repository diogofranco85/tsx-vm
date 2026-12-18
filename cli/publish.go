package main

import (
	"errors"
	"fmt"

	"github.com/diogofranco85/tsx-vm/compiler"
)

const publishUsage = "usage: tsv publish [--sign <keyfile>] [--dry-run] [--tag <name>] [--registry-token-env <NAME>]"

// cmdPublish is `tsv publish`: build the project's library and push it to the
// registry named by "repository" in tsv.package.json.
func cmdPublish(args []string) error {
	var o compiler.PublishOptions
	for i := 0; i < len(args); i++ {
		next := func() (string, error) {
			if i+1 >= len(args) {
				return "", errors.New(args[i] + " needs a value\n" + publishUsage)
			}
			i++
			return args[i], nil
		}
		var err error
		switch args[i] {
		case "--dry-run":
			o.DryRun = true
		case "--sign":
			o.SignKey, err = next()
		case "--registry-token-env":
			o.TokenEnv, err = next()
		case "--tag":
			var t string
			if t, err = next(); err == nil {
				o.Tags = append(o.Tags, t)
			}
		default:
			return errors.New(publishUsage)
		}
		if err != nil {
			return err
		}
	}
	rp, err := resolvePerms(".", &permFlags{}, "")
	if err != nil {
		return err
	}
	o.Build = rp.build()
	r, err := compiler.Publish(".", o)
	if err != nil {
		return err
	}
	if o.DryRun {
		fmt.Printf("%s\n\nmanifest %s\n", r.Manifest, r.Digest)
		for _, l := range r.Layers {
			fmt.Printf("  %s %d bytes %s\n", l.Digest, l.Size, l.MediaType)
		}
		fmt.Printf("dry run: nothing was pushed to %s\n", r.Ref)
		return nil
	}
	fmt.Printf("published %s (%s)\n", r.Ref, r.Digest)
	if r.KeyID != "" {
		fmt.Printf("signed with key %s\n", r.KeyID)
	}
	return nil
}

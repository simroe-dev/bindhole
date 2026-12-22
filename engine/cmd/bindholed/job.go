package main

import (
	"context"
	"fmt"
	"io"

	"bindhole/engine/internal/config"
)

// job is something that bindholed does for the installer or the bindhole command,
// instead of being the daemon. All that the daemon can do is in the API, but these
// also have to work before it runs.
type job func(ctx context.Context, cfg config.Config, out io.Writer) error

// getSetting prints a setting, so that scripts do not have to read the config file.
func getSetting(key string) job {
	return func(_ context.Context, cfg config.Config, out io.Writer) error {
		value, err := cfg.Get(key)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, value)
		return err
	}
}

// addInclude adds the line to named.conf without which bindhole cannot add zones.
func addInclude(path string) job {
	return func(ctx context.Context, cfg config.Config, out io.Writer) error {
		conf := namedConf(cfg)
		added, err := conf.AddInclude(ctx, path)
		if err != nil {
			return err
		}
		if added {
			fmt.Fprintf(out, "%s now includes %s\n", path, conf.ZoneConf)
		} else {
			fmt.Fprintf(out, "%s already includes %s\n", conf.Path, conf.ZoneConf)
		}
		return nil
	}
}

// removeInclude removes the line again.
func removeInclude(ctx context.Context, cfg config.Config, out io.Writer) error {
	conf := namedConf(cfg)
	path, err := conf.RemoveInclude(ctx)
	if err != nil {
		return err
	}
	if path != "" {
		fmt.Fprintf(out, "%s no longer includes %s\n", path, conf.ZoneConf)
	} else {
		fmt.Fprintf(out, "%s does not include %s\n", conf.Path, conf.ZoneConf)
	}
	return nil
}

// do runs a job with the settings from the config file.
func (j job) do(ctx context.Context, configPath string, out io.Writer) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	return j(ctx, cfg, out)
}

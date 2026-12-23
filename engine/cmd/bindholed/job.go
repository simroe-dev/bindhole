package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"bindhole/engine/internal/config"
)

// job does work for the installer and the bindhole command without the daemon,
// as it also has to work before that runs.
type job func(ctx context.Context, cfg config.Config, out io.Writer) error

// getSetting spares the scripts from parsing the config file.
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

// removeDefaults undoes what bindholed closed in named.conf, for uninstall.sh
// --purge.
func removeDefaults(ctx context.Context, cfg config.Config, out io.Writer) error {
	cfg.Bind.InsecureDefaults = true
	changes, _, err := namedConf(cfg).ApplyDefaults(ctx)
	if err != nil || changes == nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s: %s\n", cfg.Bind.NamedConf, strings.Join(changes, "; "))
	return err
}

// checkDelete lets uninstall.sh --purge see every refusal before it deletes the
// first zone.
func checkDelete(ctx context.Context, cfg config.Config, _ io.Writer) error {
	zones := newZones(cfg, namedConf(cfg))
	names, err := zones.List()
	if err != nil {
		return err
	}
	var refused []error
	for _, name := range names {
		if err := zones.CheckDelete(ctx, name); err != nil {
			refused = append(refused, fmt.Errorf("%s: %w", name, err))
		}
	}
	return errors.Join(refused...)
}

func (j job) do(ctx context.Context, configPath string, out io.Writer) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	return j(ctx, cfg, out)
}

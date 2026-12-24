package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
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
		used, err := findPrograms(cfg)
		if err != nil {
			return err
		}
		conf := used.namedConf(cfg)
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
	used, err := findPrograms(cfg)
	if err != nil {
		return err
	}
	conf := used.namedConf(cfg)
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
	used, err := findPrograms(cfg)
	if err != nil {
		return err
	}
	changes, _, err := used.namedConf(cfg).ApplyDefaults(ctx)
	if err != nil || changes == nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s: %s\n", cfg.Bind.NamedConf, strings.Join(changes, "; "))
	return err
}

// webOptions are the options of install.sh for the web UI.
type webOptions struct{ tls, systemPorts bool }

// apply keeps the host of listen, so that a UI for this server only stays one.
func (o webOptions) apply(cfg config.Config) config.Config {
	if o.systemPorts {
		host, _, _ := net.SplitHostPort(cfg.Listen) // Load has checked it
		cfg.Listen, cfg.TLSPort = net.JoinHostPort(host, "80"), 443
	}
	cfg.TLS = cfg.TLS || o.tls
	return cfg
}

// setUpWeb writes the options into the config file.
func setUpWeb(configPath string, options webOptions) job {
	return func(_ context.Context, cfg config.Config, out io.Writer) error {
		next := options.apply(cfg)
		if err := portsFree(cfg, next); err != nil {
			return fmt.Errorf("%s is unchanged: %w", configPath, err)
		}
		if err := config.SaveWeb(configPath, next); err != nil {
			return err
		}
		_, err := fmt.Fprintf(out, "Set listen = %q, tls = %t and tls_port = %d in %s\n",
			next.Listen, next.TLS, next.TLSPort, configPath)
		return err
	}
}

// portsFree fails if another program has a port that the web UI is to get, as
// bindholed could then not start.
func portsFree(now, next config.Config) error {
	own := webAddresses(now)
	for _, address := range webAddresses(next) {
		if slices.Contains(own, address) {
			continue // bindholed itself may listen there
		}
		l, err := listen(address)
		if err != nil {
			return err
		}
		if err := l.Close(); err != nil {
			return err
		}
	}
	return nil
}

// webAddresses has the one of the web UI first.
func webAddresses(cfg config.Config) []string {
	if !cfg.TLS {
		return []string{cfg.Listen}
	}
	return []string{cfg.TLSAddress(), cfg.Listen}
}

// checkDelete lets uninstall.sh --purge see every refusal before it deletes the
// first zone.
func checkDelete(ctx context.Context, cfg config.Config, _ io.Writer) error {
	used, err := findPrograms(cfg)
	if err != nil {
		return err
	}
	zones := used.zones(cfg, used.namedConf(cfg))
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

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"

	"bindhole/engine/internal/config"
)

// command is what the flags ask for. Without one, it is the web process.
type command struct {
	run    func(context.Context) error
	flag   string // that chose run
	daemon bool   // it logs its failure, as systemd starts it
	config string // the path of the config file
	web    webOptions
}

// choose refuses two flags that each want something else, as only one could win.
func (c *command) choose(name string, run func(context.Context) error) error {
	if c.flag != "" {
		return fmt.Errorf("it does not go together with -%s", c.flag)
	}
	c.flag, c.run, c.daemon = name, run, false
	return nil
}

// job adds a flag without a value that chooses j.
func (c *command) job(flags *flag.FlagSet, name, usage string, j job) {
	flags.BoolFunc(name, usage, func(string) error {
		return c.choose(name, func(ctx context.Context) error { return j.do(ctx, c.config, os.Stdout) })
	})
}

// jobWith adds a flag that chooses the job for its value.
func (c *command) jobWith(flags *flag.FlagSet, name, usage string, jobFor func(string) job) {
	flags.Func(name, usage, func(value string) error {
		return c.choose(name, func(ctx context.Context) error {
			return jobFor(value).do(ctx, c.config, os.Stdout)
		})
	})
}

const webFlags = "enable-tls or -system-ports"

// webOption adds a flag that changes the web settings, which go together.
func (c *command) webOption(flags *flag.FlagSet, name, usage string, set *bool) {
	flags.BoolFunc(name, usage, func(string) error {
		*set = true
		if c.flag == webFlags {
			return nil
		}
		return c.choose(webFlags, func(ctx context.Context) error {
			return setUpWeb(c.config, c.web).do(ctx, c.config, os.Stdout)
		})
	})
}

type process func(ctx context.Context, configPath string, at sockets) error

// process adds a flag for one of the processes that systemd starts.
func (c *command) process(flags *flag.FlagSet, name, usage string, run process) {
	flags.BoolFunc(name, usage, func(string) error {
		err := c.choose(name, func(ctx context.Context) error {
			return run(ctx, c.config, systemSockets)
		})
		c.daemon = true
		return err
	})
}

// parseFlags prints to messages what is wrong.
func parseFlags(args []string, messages io.Writer) (*command, error) {
	c := &command{daemon: true}
	c.run = func(ctx context.Context) error { return runWeb(ctx, systemSockets) }
	flags := flag.NewFlagSet("bindholed", flag.ContinueOnError)
	flags.SetOutput(messages)
	flags.StringVar(&c.config, "config", config.DefaultPath, "path of the config `file`")
	showVersion := flags.Bool("version", false, "print the version and exit")
	c.process(flags, "worker",
		"check logins and change BIND, as bindholed-worker.service does", runWorker)
	c.process(flags, "helper",
		"do what needs all rights of root, as bindholed-helper.service does", runHelper)
	c.process(flags, "sync",
		"send what the worker has for other servers, as bindholed-sync.service does", runSync)
	c.jobWith(flags, "get",
		"print the setting with this `key`, like bind.zone_dir, and exit", getSetting)
	c.jobWith(flags, "view",
		"print what bindholed-worker.service hides and shows of a system of this `family`,\n"+
			"like Debian, and exit",
		func(family string) job { return unitView(c.config, family) })
	c.jobWith(flags, "add-include",
		"add the include line for the zones of bindhole to this `file`,\n"+
			"which is named.conf or a part of it, and exit", addInclude)
	c.job(flags, "remove-include",
		"remove that line if bindhole has no more zones, and exit", removeInclude)
	c.job(flags, "check-delete",
		"fail if bindhole cannot delete all zones, and exit", checkDelete)
	c.job(flags, "remove-defaults",
		"remove what bindholed closed in named.conf, and exit", removeDefaults)
	c.webOption(flags, "enable-tls",
		"set tls = true in the config file, and exit", &c.web.tls)
	c.webOption(flags, "system-ports",
		"move the web UI to port 80, and 443 with TLS, in the config file, and exit",
		&c.web.systemPorts)
	c.jobWith(flags, "api",
		"send `\"METHOD path\"` with the JSON of stdin to the API as root, print the answer, and exit",
		func(call string) job { return callAPI(systemSockets.worker, call, os.Stdin) })
	flags.Func("ask",
		"print what bindholed answers on its socket for `path`, and exit", func(path string) error {
			// Not a job, as it needs no config file, which only root can read.
			return c.choose("ask", func(ctx context.Context) error {
				return ask(ctx, systemSockets.reader, path, os.Stdout)
			})
		})
	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	if flags.NArg() > 0 {
		err := fmt.Errorf("unexpected argument %q", flags.Arg(0))
		_, _ = fmt.Fprintln(messages, "bindholed:", err) // there is nowhere else to say it
		return nil, err
	}
	if *showVersion {
		c.daemon, c.run = false, printVersion
	}
	return c, nil
}

func printVersion(context.Context) error {
	_, err := fmt.Println(version)
	return err
}

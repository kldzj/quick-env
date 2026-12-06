"""Drive qe through a real pty like a person would, and check what they'd see."""
import atexit, os, re, shutil, signal, subprocess, sys, tempfile, termios, time, select

BIN = sys.argv[1]
QE = os.path.join(BIN, "qe")
QENV = os.path.join(BIN, "qenv")
# Where commands run unless a case says otherwise: outside git and any folder
# with values, so qenv behaves as v0.1 did.
PLAIN = os.path.realpath(tempfile.mkdtemp())
atexit.register(shutil.rmtree, PLAIN, True)
MACOS = sys.platform == "darwin"
# In a macOS desktop session a locked keychain brings up an unlock dialog for whoever runs this.
DESKTOP = MACOS and subprocess.run(["launchctl", "managername"], capture_output=True, text=True).stdout.strip() == "Aqua"
failures = 0

# Records the terminal settings right before and after the program, from inside its
# terminal: on macOS that terminal is gone for everyone else once the program exits.
WRAP = 'printf "TTY-BEFORE:%s\\n" "$(stty -g)"; "$@"; s=$?; printf "\\nTTY-AFTER:%s\\n" "$(stty -g)"; exit $s'


def ignore_pendin(state):
    """macOS's kernel sets PENDIN ("re-process pending input") by itself whenever a
    terminal switches back to canonical mode; it isn't a setting anyone restores."""
    if not MACOS:
        return state
    pendin = getattr(termios, "PENDIN", 0x20000000)
    return re.sub(r"lflag=([0-9a-f]+)", lambda m: "lflag=%x" % (int(m.group(1), 16) & ~pendin), state)


def kill(p):
    """Kill the program and everything it started; macOS sometimes refuses the group kill."""
    for k in (lambda: os.killpg(p.pid, signal.SIGKILL), p.kill):
        try:
            k()
            return
        except OSError:
            pass


def run(args, steps, timeout=5, env=None, prog=None, cwd=PLAIN):
    master, slave = os.openpty()

    def ctty():
        os.setsid()
        import fcntl
        fcntl.ioctl(0, termios.TIOCSCTTY, 0)

    p = subprocess.Popen(["sh", "-c", WRAP, "sh", prog or QE] + args, stdin=slave, stdout=slave, stderr=slave,
                         preexec_fn=ctty, close_fds=True, env=env, cwd=cwd)
    out = b""

    def pump(until=None, t=timeout):
        nonlocal out
        end = time.time() + t
        while time.time() < end:
            if until is not None and until in out:
                return True
            r, _, _ = select.select([master], [], [], 0.05)
            if r:
                try:
                    out += os.read(master, 4096)
                except OSError:
                    break
            elif until is None and p.poll() is not None:
                break
        return until is None or until in out

    for wait_for, send in steps:
        if wait_for is not None and not pump(wait_for.encode()):
            print(f"   !! timed out waiting for {wait_for!r}; output so far: {out!r}")
            kill(p)
            return out.decode(errors="replace"), None, False
        if isinstance(send, float):
            time.sleep(send)
            pump(t=0.1)
        elif callable(send):
            send(p)
        else:
            os.write(master, send.encode())
    # Keep reading while waiting: the program blocks once the terminal's buffer is
    # full, and macOS's is small.
    pump(t=timeout)
    if p.poll() is None:
        kill(p)
    try:
        p.wait(timeout=1)
    except subprocess.TimeoutExpired:
        pass
    pump(t=0.3)
    os.close(master); os.close(slave)
    text = out.decode(errors="replace")
    states = {k: ignore_pendin(v) for k, v in re.findall(r"TTY-(BEFORE|AFTER):(\S+)", text)}
    restored = "BEFORE" in states and states.get("BEFORE") == states.get("AFTER")
    return text, p.returncode, restored


def check(name, cond, out):
    global failures
    print(("ok   " if cond else "FAIL ") + name)
    if not cond:
        failures += 1
        print("     output:", repr(out))


# 1. the basic case: one @ as its own argument; also checks the command sees a normal (cooked) terminal
probe = 'printf "[%s]\\n" "$1"; stty -a | tr " " "\\n" | grep -E -x -- "-?icanon"'
out, code, restored = run(["sh", "-c", probe, "api-key", "@"], [
    ("(api-key): ", "  supersecretvalue1234 \r"),
    ("enter to run", "\r"),
])
check("standalone @: secret reaches the command, trimmed", "[supersecretvalue1234]" in out, out)
check("standalone @: preview masks all but last 4", "••••••••1234" in out and "supersecret" not in out.split("[")[0], out)
check("standalone @: one dot per typed char", "•" * 20 in out, out)
check("standalone @: command runs with a normal terminal (icanon on)", "\nicanon" in out.replace("\r", ""), out)
check("standalone @: exit code 0", code == 0, out)
check("standalone @: terminal restored", restored, out)

# 2. env var mode
out, code, restored = run(["-e", "FOO", "sh", "-c", 'echo "FOO=$FOO"'], [
    ("(FOO): ", "abc\r"),
    ("enter to run", "\r"),
])
check("-e: env var set", "FOO=abc" in out, out)
check("-e: short secret fully masked in preview", "FOO=•••••••• sh -c" in out, out)

# 2b. -e replaces a value that's already exported, instead of adding a duplicate
for prog, name in ((["sh", "-c", 'echo "FOO=$FOO"'], "sh"), (["printenv", "FOO"], "printenv")):
    out, code, restored = run(["-e", "FOO"] + prog, [
        ("(FOO): ", "new\r"),
        ("enter to run", "\r"),
    ], env={**os.environ, "FOO": "old"})
    check(f"-e over existing var: {name} sees the new value", "new" in out.split("cancel")[-1] and "old" not in out, out)

# 3. multiple placeholders, asked in order, = form
out, code, restored = run(["printf", "%s|%s\\n", "@", "--x=@"], [
    ("secret 1/2", "first\r"),
    ("secret 2/2 (x): ", "second\r"),
    ("enter to run", "\r"),
])
check("two @: both substituted in order", "first|--x=second" in out, out)

# 4. esc at the confirm step cancels, command never runs
out, code, restored = run(["sh", "-c", "echo $((40+2))", "@"], [
    ("secret", "abc\r"),
    ("enter to run", "\x1b"),
])
check("esc at confirm: not run", "42" not in out and "cancelled" in out, out)
check("esc at confirm: exit 130", code == 130, out)
check("esc at confirm: terminal restored", restored, out)

# 5. ctrl-c while typing the secret
out, code, restored = run(["sh", "-c", "echo $((40+2))", "@"], [
    ("secret", "ab\x03"),
])
check("ctrl-c at secret: not run, exit 130", "42" not in out and code == 130, out)
check("ctrl-c at secret: terminal restored", restored, out)

# 5b. an interrupt sent from outside (not Ctrl-C) while asking
def interrupt_program(p):
    """SIGINT to the program only, not the shell wrapped around it."""
    pids = subprocess.run(["pgrep", "-P", str(p.pid)], capture_output=True, text=True).stdout.split()
    for pid in pids:
        os.kill(int(pid), signal.SIGINT)


out, code, restored = run(["sh", "-c", "echo $((40+2))", "@"], [
    ("secret", "ab"),
    (None, 0.2),
    (None, interrupt_program),
])
check("SIGINT from outside at secret: not run, exit 130", "42" not in out and code == 130, out)
check("SIGINT from outside at secret: terminal restored", restored, out)

# 6. a paste with a stray extra newline must not skip the confirm step
out, code, restored = run(["sh", "-c", "echo $((40+2))", "@"], [
    ("secret", "abc\r\r"),
    ("enter to run", 0.5),
    (None, ""),
])
ran_early = "42" in out
out2 = out
check("stray newline in paste does not auto-confirm", not ran_early, out2)

# 7. empty enter asks again
out, code, restored = run(["sh", "-c", 'echo "got=$1"', "k", "@"], [
    ("(k): ", "\r"),
    (None, 0.3),
    (None, "real\r"),
    ("enter to run", "\r"),
])
check("empty input asks again", out.count("(k): ") == 2 and "got=real" in out, out)

# 8. the command's exit code comes through
out, code, restored = run(["sh", "-c", "exit 7", "@"], [
    ("secret", "abc\r"),
    ("enter to run", "\r"),
])
check("exit code passes through", code == 7, out)

# ---------------------------------------------------------------- qenv
# Only against the throwaway keyring test/run.sh starts; never your real one.
if os.environ.get("QENV_TEST_KEYRING") != "1":
    print("skip qenv cases: run them through test/run.sh")
else:
    def qenv(*args, env=None, cwd=PLAIN):
        # In a session of its own, qenv has no terminal: a prompt fails at once
        # instead of waiting on whoever runs the tests.
        return subprocess.run([QENV, *args], capture_output=True, env=env, cwd=cwd, timeout=20,
                              start_new_session=True)

    def save(name, value, cwd, *flags, env=None, key="\r"):
        """qenv set in a terminal; key answers the preview (esc cancels)."""
        return run(["set", *flags, name], [(f"({name}): ", value + "\r"), ("enter to save", key)],
                   env=env, prog=QENV, cwd=cwd)

    def vals(cwd, env=None):
        """What commands in cwd get. qenv run stays quiet, so anything on stderr
        is appended for the failure output."""
        env = {k: v for k, v in (env or os.environ).items()
               if k not in ("DATABASE_URL", "ACME_API_KEY", "OPENROUTER_API_KEY")}
        r = qenv("run", "--no-mask", "--", "sh", "-c",
                 'printf "%s|%s|%s" "$DATABASE_URL" "$ACME_API_KEY" "$OPENROUTER_API_KEY"', cwd=cwd, env=env)
        return r.stdout.decode() + r.stderr.decode()

    def git(*args):
        """git with no config but its own, and nothing from the environment it runs in."""
        env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
        env.update(GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1",
                   GIT_AUTHOR_NAME="qenv test", GIT_AUTHOR_EMAIL="qenv-test@example.invalid",
                   GIT_COMMITTER_NAME="qenv test", GIT_COMMITTER_EMAIL="qenv-test@example.invalid")
        subprocess.run(["git", *args], env=env, check=True, capture_output=True)

    def disp(p, env=None):
        """folder.Display for these tests' paths: home shows as ~. (None of them has
        the control characters Display would quote.)"""
        env = env or os.environ
        home = os.path.realpath(env["HOME"]) if env.get("HOME") else ""
        if home and home != "/":
            if p == home:
                return "~"
            if p.startswith(home + "/"):
                return "~" + p[len(home):]
        return p

    def carg(p):
        """commandArg: a folder as one shell word, with a leading ~/ left unquoted."""
        def word(s):
            safe = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._~+@%,=:-"
            if s and all(c in safe for c in s):
                return s
            return "'" + s.replace("'", "'\\''") + "'"
        s = disp(p)
        if s == "~":
            return s
        if s.startswith("~/"):
            return "~/" + word(s[2:])
        return word(s)

    def no_keyring(env=None):
        """env with no keyring qenv can reach, so a refusal shows it came before the
        keyring opened: no unlock dialog just to refuse."""
        env = {k: v for k, v in (env or os.environ).items() if k != "DBUS_SESSION_BUS_ADDRESS"}
        env["XDG_RUNTIME_DIR"] = tempfile.mkdtemp(dir=T)  # no bus socket in it
        env["QENV_KEYCHAIN"] = os.path.join(T, "no-such.keychain-db")
        return env

    def lock_keyring():
        if MACOS:
            cmd = ["security", "lock-keychain", os.environ["QENV_KEYCHAIN"]]
        else:
            cmd = ["busctl", "--user", "call", "org.freedesktop.secrets", "/org/freedesktop/secrets",
                   "org.freedesktop.Secret.Service", "Lock", "ao", "1", "/org/freedesktop/secrets/collection/login"]
        subprocess.run(cmd, check=True, capture_output=True)

    # The Go keyring tests clean up after themselves, so qenv starts from an empty keyring.
    r = qenv("ls")
    check("qenv ls when empty: says so", r.returncode == 0 and r.stdout == b"" and b"no saved variables" in r.stderr, r)
    r = qenv("ls", "--all")
    check("qenv ls --all when empty: says so", r.returncode == 0 and r.stdout == b"" and
          r.stderr.decode() == "no saved variables · add one with: qenv set NAME\n", r)

    out, code, restored = run(["set", "HF_TOKEN"], [
        ("(HF_TOKEN): ", "  hf_secretvalue1234 \r"),
        ("enter to save", "\r"),
    ], prog=QENV)
    check("qenv set: preview masks the value", "HF_TOKEN=••••••••1234" in out and "replaces" not in out, out)
    check("qenv set: saved", code == 0 and "saved HF_TOKEN" in out, out)
    check("qenv set: terminal restored", restored, out)

    r = qenv("get", "HF_TOKEN")
    check("qenv get: exact value, trimmed, no trailing newline", r.returncode == 0 and r.stdout == b"hf_secretvalue1234", r)

    out, code, restored = run(["set", "HF_TOKEN"], [
        ("(HF_TOKEN): ", "hf_othervalue5678\r"),
        ("enter to save", "\x1b"),
    ], prog=QENV)
    check("qenv set over existing: preview shows what it replaces",
          "HF_TOKEN=••••••••5678  (replaces ••••••••1234)" in out, out)
    check("qenv set, esc: old value kept", code == 130 and qenv("get", "HF_TOKEN").stdout == b"hf_secretvalue1234", out)

    out, code, restored = run(["set", "PIN"], [("(PIN): ", "1234\r"), ("enter to save", "\r")], prog=QENV)
    r = qenv("ls")
    check("qenv ls: sorted, aligned, masked",
          r.stdout.decode() == "HF_TOKEN  ••••••••1234\nPIN       ••••••••\n", r)

    r = qenv("run", "--", "sh", "-c", 'echo "out=$HF_TOKEN pin=$PIN"; echo "err=$HF_TOKEN" >&2')
    check("qenv run captured: stdout masked, short values left alone",
          r.stdout == b"out=[qenv:HF_TOKEN] pin=1234\n", r)
    check("qenv run captured: stderr masked", r.stderr == b"err=[qenv:HF_TOKEN]\n", r)

    r = qenv("run", "--", "sh", "-c", 't=$HF_TOKEN; printf "a%s" "${t%????}"; sleep 0.3; printf "%sb\\n" "${t#${t%????}}"')
    check("qenv run captured: value split across two writes still masked", r.stdout == b"a[qenv:HF_TOKEN]b\n", r)

    r = qenv("run", "--no-mask", "--", "sh", "-c", 'echo "$HF_TOKEN"')
    check("qenv run --no-mask: raw value", r.stdout == b"hf_secretvalue1234\n", r)

    r = qenv("run", "--no-mask", "--", "printenv", "HF_TOKEN", env={**os.environ, "HF_TOKEN": "old"})
    check("qenv run: replaces a value already in the environment", r.stdout == b"hf_secretvalue1234\n", r)

    out, code, restored = run(["run", "--", "sh", "-c", 'test -t 1 && echo "tty $HF_TOKEN"'], [], prog=QENV)
    check("qenv run in a terminal: output untouched, command sees the terminal",
          "tty hf_secretvalue1234" in out and code == 0, out)

    # Ctrl-C while qenv run masks the output: the command gets it from the terminal
    # and its last words still come through.
    inner = 'trap "echo got-INT; exit 3" INT; echo started; while :; do sleep 0.1; done'
    outer = f"{QENV} run -- sh -c '{inner}' </dev/null | (trap '' INT; cat)"
    out, code, restored = run(["-c", outer], [("started", 0.2), (None, "\x03")], prog="sh")
    check("qenv run captured, Ctrl-C in the terminal: command gets it, output flushed", "got-INT" in out, out)

    r = qenv("run", "--", "sh", "-c", "exit 7")
    check("qenv run captured: exit code passes through", r.returncode == 7, r)
    r = qenv("run", "--", "sh", "-c", "kill -TERM $$")
    check("qenv run captured: death by signal reported as 128+n", r.returncode == 143, r)
    r = qenv("run", "--", "no-such-command-xyz")
    check("qenv run: unknown command → 127", r.returncode == 127, r)

    r = qenv("env")
    check("qenv env: quoted export lines",
          r.stdout == b"export HF_TOKEN='hf_secretvalue1234'\nexport PIN='1234'\n" and r.returncode == 0, r)
    r2 = subprocess.run(["sh", "-c", 'eval "$1"; printf "%s" "$HF_TOKEN"', "sh", r.stdout.decode()], capture_output=True)
    check("qenv env: eval loads the value", r2.stdout == b"hf_secretvalue1234", r2)

    if not MACOS:
        no_bus = {k: v for k, v in os.environ.items() if k != "DBUS_SESSION_BUS_ADDRESS"}
        no_bus["XDG_RUNTIME_DIR"] = tempfile.mkdtemp(dir=PLAIN)  # no bus socket in it; removed with PLAIN
        t0 = time.time()
        r = qenv("env", env=no_bus)
        check("qenv env without a session bus: silent, nothing loaded, fast",
              r.returncode == 0 and r.stdout == b"" and r.stderr == b"" and time.time() - t0 < 1, r)

    r = qenv("rm", "HF_TOKEN", "NOPE")
    check("qenv rm: removes, reports unknown names",
          r.returncode == 1 and b"removed the global HF_TOKEN" in r.stderr and b"no saved variable NOPE" in r.stderr, r)
    check("qenv rm: value is gone", qenv("get", "HF_TOKEN").returncode == 1, r)

    # ------------------------------------------------ values for folders
    # T/clients/acme is a plain folder and api a repository inside it, with a
    # worktree at T/api-fix; web and T/elsewhere have no values of their own.
    T = os.path.realpath(tempfile.mkdtemp())
    atexit.register(shutil.rmtree, T, True)
    acme = os.path.join(T, "clients", "acme")
    api = os.path.join(acme, "api")
    src = os.path.join(api, "src")
    web = os.path.join(acme, "web")
    elsewhere = os.path.join(T, "elsewhere")
    api_fix = os.path.join(T, "api-fix")
    for d in (src, web, elsewhere):
        os.makedirs(d)
    git("init", "-q", api)
    git("-C", api, "commit", "-q", "--allow-empty", "-m", "first")
    git("-C", api, "worktree", "add", "-q", api_fix)

    # 1
    out, code, _ = save("OPENROUTER_API_KEY", "sk-or-global-77dc", elsewhere)
    check("set outside any project: saves for every folder",
          "enter to save for every folder · esc" in out and code == 0, out)

    # 2
    out, code, _ = save("ACME_API_KEY", "acme-secret-3f9a", acme, "-p")
    check("set -p: makes a plain folder a project",
          f"enter to save for {disp(acme)} (-g: for every folder) · esc" in out and code == 0, out)

    # 3
    out, code, _ = save("DATABASE_URL", "postgres://api-a91f", src)
    check("set in a repository's subfolder: saves for the repository",
          f"enter to save for {disp(api)} (-g: for every folder) · esc" in out and code == 0, out)

    # 17: a shell that reached the folder through a symlink has $PWD on the link
    link = os.path.join(T, "link")
    os.symlink(api, link)
    got = vals(os.path.join(link, "src"), env={**os.environ, "PWD": os.path.join(link, "src")})
    check("symlinked cwd: same folder as its real path", got.startswith("postgres://api-a91f|"), got)

    # 4
    for d, want in ((src, "postgres://api-a91f|acme-secret-3f9a|sk-or-global-77dc"),
                    (api_fix, "postgres://api-a91f|acme-secret-3f9a|sk-or-global-77dc"),
                    (web, "|acme-secret-3f9a|sk-or-global-77dc"),
                    (elsewhere, "||sk-or-global-77dc")):
        got = vals(d)
        check(f"layers: {os.path.relpath(d, T)} gets what applies there", got == want, got)

    # 5 (PIN is left over from the v0.1 cases above)
    r = qenv("ls", cwd=src)
    w = max(len(disp(api)), len(disp(acme)), len("global"))
    row = lambda name, source, mask: f"  {name:<18}  {source:<{w}}  {mask}\n"
    want = (disp(api) + "\n" + row("DATABASE_URL", disp(api), "••••••••a91f") +
            row("ACME_API_KEY", disp(acme), "••••••••3f9a") +
            row("OPENROUTER_API_KEY", "global", "••••••••77dc") + row("PIN", "global", "••••••••"))
    check("ls in a project: where each value comes from",
          r.returncode == 0 and r.stdout.decode() == want and r.stderr == b"", r)

    # 6
    r = qenv("run", "--", "sh", "-c", "echo $DATABASE_URL", cwd=api)
    check("run in a project: folder value masked, nothing announced",
          r.returncode == 0 and r.stdout == b"[qenv:DATABASE_URL]\n" and r.stderr == b"", r)

    # 7
    r = qenv("get", "DATABASE_URL", cwd=src)
    check("get in a project: the folder's value", r.returncode == 0 and r.stdout == b"postgres://api-a91f", r)
    r = qenv("env", cwd=api)
    check("env in a project: the folder values",
          r.returncode == 0 and r.stderr == b"" and b"export DATABASE_URL='postgres://api-a91f'\n" in r.stdout
          and b"export ACME_API_KEY='acme-secret-3f9a'\n" in r.stdout, r)

    # 8
    out, code, _ = save("ACME_API_KEY", "other-acme-0099", src, key="\x1b")
    check("set preview: says what the value would override",
          f"ACME_API_KEY=••••••••0099  (overrides {disp(acme)}'s ••••••••3f9a)" in out, out)
    got = vals(src)
    check("set, esc: nothing saved", code == 130 and got == "postgres://api-a91f|acme-secret-3f9a|sk-or-global-77dc", got)

    # 9
    out, code, _ = save("ACME_API_KEY", "acme-global-0042", api, "-g")
    check("set -g in a project: saved globally, says the folder's own value still wins",
          "enter to save for every folder · esc" in out and
          f"saved ACME_API_KEY for every folder · here {disp(acme)}'s own value still wins" in out and code == 0, out)

    # 10
    r = qenv("rm", "ACME_API_KEY", cwd=api)
    check("rm of a value from a folder above: refused, names what provides it",
          r.returncode == 1 and r.stderr.decode() == f"qenv: {disp(api)} has no ACME_API_KEY of its own · it comes from "
          f"{disp(acme)} (qenv forget {carg(acme)} ACME_API_KEY)\n", r)

    # 11
    before = vals(elsewhere)
    r = qenv("rm", "OPENROUTER_API_KEY", cwd=api)
    check("rm of a global value in a project: refused, needs -g",
          r.returncode == 1 and r.stderr.decode() == f"qenv: {disp(api)} has no OPENROUTER_API_KEY of its own · "
          "to remove the global one: qenv rm -g OPENROUTER_API_KEY\n", r)
    got = vals(elsewhere)
    check("rm of a global value in a project: global value kept", got == before and "sk-or-global-77dc" in got, got)

    # 12
    out, code, _ = save("DATABASE_URL", "postgres://global-0000", elsewhere, "-g")
    r = qenv("rm", "DATABASE_URL", cwd=api)
    check("rm in a project: removes its own value, says the global one applies now",
          code == 0 and r.returncode == 0 and
          r.stderr.decode() == f"removed DATABASE_URL for {disp(api)} · commands here now get the global value\n", (out, r))
    got = vals(api)
    check("rm in a project: commands there get the global value", got.startswith("postgres://global-0000|"), got)

    # 13
    r = qenv("rm", "-g", "ACME_API_KEY", cwd=api)
    check("rm -g: removes the global value, says the folder's own still wins",
          r.returncode == 0 and r.stderr.decode() ==
          f"removed the global ACME_API_KEY · commands here still get {disp(acme)}'s own value\n", r)

    # 14: refused without a terminal or a keyring, so the refusal came before
    # either was needed
    home = os.path.join(T, "home")
    os.makedirs(os.path.join(home, "notes"))
    as_home = {**os.environ, "HOME": home}
    r = qenv("set", "-p", "X", cwd=home, env=no_keyring(as_home))
    check("set -p in the home folder: refused before asking or opening the keyring",
          r.returncode == 1 and r.stderr == "qenv: your home folder can't have values of its own · "
          "save globally with: qenv set -g X\n".encode(), r)
    r = qenv("set", "-p", "X", cwd="/", env=no_keyring(as_home))
    check("set -p in /: refused before asking or opening the keyring",
          r.returncode == 1 and r.stderr == "qenv: / can't have values of its own · "
          "save globally with: qenv set -g X\n".encode(), r)

    # 15: a dotfiles repository at home doesn't make everything one project
    git("init", "-q", home)
    out, code, _ = save("X", "x-value", os.path.join(home, "notes"), env=as_home, key="\x1b")
    check("dotfiles repository at home: set saves for every folder",
          "enter to save for every folder · esc" in out and code == 130, out)

    # 16: a .git file planted to borrow the worktree's record gets nothing of acme's,
    # the folder above api (api has no values of its own by now). The global
    # DATABASE_URL from case 12 is what applies everywhere.
    evil = os.path.join(T, "evil")
    os.makedirs(evil)
    with open(os.path.join(evil, ".git"), "w") as f:
        f.write(f"gitdir: {api}/.git/worktrees/api-fix\n")
    got = vals(evil)
    check("planted .git: only the global values",
          got == "postgres://global-0000||sk-or-global-77dc" and got == vals(elsewhere), got)

    # 18: the shell's folder was deleted under it
    globals_env = qenv("env", cwd=elsewhere).stdout.decode()
    script = 'mkdir d && cd d && rmdir ../d && "$1" run -- true; echo "run=$?"; "$1" env 2>&1; echo "env=$?"'
    r = subprocess.run(["sh", "-c", script, "sh", QENV], cwd=T, capture_output=True, timeout=20, start_new_session=True)
    check("deleted cwd: run says it can't tell which folder this is",
          r.stderr == b"qenv: can't tell which folder this is: it no longer exists\n" and r.stdout.startswith(b"run=1\n"), r)
    check("deleted cwd: env prints the global values, nothing else",
          "export OPENROUTER_API_KEY='sk-or-global-77dc'\n" in globals_env and
          r.stdout.decode() == "run=1\n" + globals_env + "env=0\n", (globals_env, r))

    # 19
    r = qenv("set", "-g", "-p", "X")
    check("set -g -p: usage error", r.returncode == 2 and r.stderr == b"qenv: -g and -p can't be combined\n", r)

    # ------------------------------------------------ moving and forgetting
    # shop, shop2 and shop3 are separate repositories. A folder is gone once it's
    # renamed away, as when you move a repository.
    def repo(d):
        os.makedirs(d, exist_ok=True)
        git("init", "-q", d)
        git("-C", d, "commit", "-q", "--allow-empty", "-m", "first")

    def headers():
        """The folders qenv ls --all lists, as shown, without their notes. When
        ls --all fails, that's a failure of its own: a check that a folder
        isn't listed would pass on no output."""
        r = qenv("ls", "--all")
        if r.returncode != 0:
            check("ls --all, for the folders it lists", False, r)
        return [line.split("  (")[0] for line in r.stdout.decode().splitlines() if not line.startswith("  ")]

    def shell(line, **env):
        """A suggested command line, run in a shell as you'd paste it, with qenv the binary under test."""
        return subprocess.run(["sh", "-c", 'qenv() { "$QENV" "$@"; }; ' + line], env={**os.environ, "QENV": QENV, **env},
                              cwd=PLAIN, capture_output=True, timeout=20, start_new_session=True)

    def flagged(f, env=None):
        """ls --all's line for folder f, flagged as gone, or None."""
        out = qenv("ls", "--all", env=env).stdout.decode()
        return next((line for line in out.splitlines() if line.startswith(disp(f, env) + "  (")), None)

    # A row of qenv ls --all: names pad to the longest one saved, OPENROUTER_API_KEY.
    arow = lambda name, mask: f"  {name:<18}  {mask}\n"
    shop, shop_moved, shop2, shop3 = (os.path.join(T, d) for d in ("shop", "shop-moved", "shop2", "shop3"))
    nowhere = os.path.join(T, "nowhere")
    repo(shop)
    repo(shop2)

    # 1
    out, code, _ = save("DATABASE_URL", "postgres://shop-1111", shop)
    os.rename(shop, shop_moved)
    r = qenv("ls", "--all")
    gone = (f"{disp(shop)}  (folder no longer exists · qenv mv {carg(shop)} NEW_FOLDER, or qenv forget {carg(shop)})\n"
            + arow("DATABASE_URL", "••••••••1111"))
    check("ls --all: flags a folder that no longer exists",
          code == 0 and r.returncode == 0 and gone in r.stdout.decode(), (out, r))

    # 2: from a subfolder, as the values go to the repository, not the folder mv runs in
    shop_moved_src = os.path.join(shop_moved, "src")
    os.makedirs(shop_moved_src)
    r = qenv("mv", shop, cwd=shop_moved_src)
    check("mv OLD in the moved repository: moves the values to it",
          r.returncode == 0 and r.stderr.decode() == f"moved DATABASE_URL from {disp(shop)} to {disp(shop_moved)}\n", r)
    got = vals(shop_moved)
    check("mv: commands in the moved repository get the value", got.startswith("postgres://shop-1111|"), got)
    check("mv: ls --all no longer lists the old folder", disp(shop) not in headers(), headers())

    # 3
    out, code, _ = save("DATABASE_URL", "postgres://shop2-2222", shop2)
    r = qenv("mv", shop_moved, shop2)
    check("mv onto a folder with its own value: refused, says how to replace it",
          code == 0 and r.returncode == 1 and r.stderr.decode() ==
          f"qenv: {disp(shop2)} already has its own DATABASE_URL · to replace it, first run: "
          f"qenv forget {carg(shop2)} DATABASE_URL\n", (out, r))
    got = vals(shop_moved), vals(shop2)
    check("mv refused: both values unchanged",
          got[0].startswith("postgres://shop-1111|") and got[1].startswith("postgres://shop2-2222|"), got)

    for what, args, env, want_code, want in (
            ("no folder", (), None, 2, "qenv: usage: qenv mv OLD [NEW]\n"),
            ("three folders", (shop_moved, shop2, shop3), None, 2, "qenv: usage: qenv mv OLD [NEW]\n"),
            ("NEW missing", (shop_moved, nowhere), None, 1, f"qenv: {disp(nowhere)}: no such folder\n"),
            ("same folder", (shop_moved, shop_moved), None, 1, "qenv: that's the same folder\n"),
            ("OLD without values", (nowhere, shop2), None, 1,
             f"qenv: {disp(nowhere)} has no values · qenv ls --all lists the folders that do\n"),
            ("into the home folder", (shop_moved, home), as_home, 1,
             "qenv: your home folder can't have values of its own\n"),
            # Commands in a linked worktree's top folder get its main folder's
            # values, so values moved there would apply nowhere.
            ("into a linked worktree, before opening the keyring", (shop_moved, api_fix), no_keyring(), 1,
             f"qenv: {disp(api_fix)} is a worktree of {disp(api)}, which holds its values · "
             f"move them there with: qenv mv {carg(shop_moved)} {carg(api)}\n")):
        r = qenv("mv", *args, env=env)
        check(f"mv refused: {what}", r.returncode == want_code and r.stderr.decode() == want, r)

    # 4: as if an earlier mv to shop3 was interrupted after saving the value there
    repo(shop3)
    out, code, _ = save("DATABASE_URL", "postgres://shop-1111", shop3)
    r = qenv("mv", shop_moved, shop3)
    check("mv resumes: the same value at NEW isn't a conflict",
          code == 0 and r.returncode == 0 and
          r.stderr.decode() == f"moved DATABASE_URL from {disp(shop_moved)} to {disp(shop3)}\n", (out, r))
    got = vals(shop3)
    check("mv resumes: OLD is done, NEW has the value",
          disp(shop_moved) not in headers() and got.startswith("postgres://shop-1111|"), (headers(), got))

    # Outside any project, NEW is the folder mv runs in; relative folders start there.
    plain_new = os.path.join(T, "plain-new")
    os.makedirs(plain_new)
    r = qenv("mv", shop3, cwd=plain_new)
    check("mv outside any project: moves to the folder it runs in",
          r.returncode == 0 and r.stderr.decode() == f"moved DATABASE_URL from {disp(shop3)} to {disp(plain_new)}\n", r)
    r = qenv("mv", "plain-new", "./shop3/", cwd=T)
    got = vals(shop3)
    check("mv with relative folders: and back",
          r.returncode == 0 and r.stderr.decode() == f"moved DATABASE_URL from {disp(plain_new)} to {disp(shop3)}\n"
          and got.startswith("postgres://shop-1111|"), (r, got))

    # Outside a repository, NEW is the folder mv runs in even inside a folder with
    # values: those aren't the values being moved, and every folder in it would
    # get the moved ones.
    clients = os.path.join(T, "clients")
    old_thing, thing, sibling = os.path.join(T, "old-thing"), os.path.join(clients, "thing"), os.path.join(clients, "sibling")
    for d in (old_thing, sibling):
        os.makedirs(d)
    out, code, _ = save("ACME_API_KEY", "clients-key-4444-abcd", clients, "-p")
    out2, code2, _ = save("DATABASE_URL", "postgres://thing-5555", old_thing, "-p")
    os.rename(old_thing, thing)
    r = qenv("mv", old_thing, cwd=thing)
    got, got_sibling = vals(thing), vals(sibling)
    check("mv OLD inside a folder with values: moves them to the folder it runs in, not the one above",
          code == code2 == 0 and r.returncode == 0
          and r.stderr.decode() == f"moved DATABASE_URL from {disp(old_thing)} to {disp(thing)}\n"
          and got.startswith("postgres://thing-5555|clients-key-4444-abcd|")
          and got_sibling.startswith("postgres://global-0000|clients-key-4444-abcd|"),
          (out, out2, r, got, got_sibling))
    # The same with a name the folder above has too: no clash, since they're
    # different folders, and the folder above keeps its own value.
    os.rename(thing, old_thing)
    r = qenv("mv", thing, old_thing)
    out, code, _ = save("ACME_API_KEY", "thing-key-6666-abcd", old_thing, "-p")
    os.rename(old_thing, thing)
    r2 = qenv("mv", old_thing, cwd=thing)
    got, got_sibling = vals(thing), vals(sibling)
    check("mv OLD inside a folder with values: a name the folder above has isn't a clash",
          r.returncode == code == r2.returncode == 0
          and got.startswith("postgres://thing-5555|thing-key-6666-abcd|")
          and got_sibling.startswith("postgres://global-0000|clients-key-4444-abcd|"),
          (r, out, r2, got, got_sibling))
    r, r2 = qenv("forget", clients), qenv("forget", thing)
    check("mv OLD inside a folder with values: cleaned up", r.returncode == r2.returncode == 0, (r, r2))

    # 5
    r = qenv("forget", shop2, "DATABASE_URL", "NOPE")
    check("forget names: deletes them, reports unknown ones",
          r.returncode == 1 and r.stderr.decode() ==
          f"qenv: {disp(shop2)} has no NOPE\ndeleted DATABASE_URL for {disp(shop2)}\n", r)
    got = vals(shop2)
    check("forget: commands there get the global value again",
          disp(shop2) not in headers() and got.startswith("postgres://global-0000|"), got)

    # 6
    r = qenv("forget", nowhere)
    check("forget a folder without values: refused",
          r.returncode == 1 and
          r.stderr.decode() == f"qenv: {disp(nowhere)} has no values · qenv ls --all lists the folders that do\n", r)
    r = qenv("forget")
    check("forget without a folder: usage error",
          r.returncode == 2 and r.stderr == b"qenv: usage: qenv forget FOLDER [NAME ...]\n", r)

    # An empty folder, as from an unset variable in a script, is no folder at all:
    # not the one it runs in, whose values stay.
    forget_use, mv_use = "forget FOLDER [NAME ...]", "mv OLD [NEW]"
    for label, args, use in (('forget ""', ("forget", ""), forget_use),
                             ('forget "" NAME', ("forget", "", "DATABASE_URL"), forget_use),
                             ('mv ""', ("mv", ""), mv_use), ('mv "" NEW', ("mv", "", shop3), mv_use),
                             ('mv OLD ""', ("mv", PLAIN, ""), mv_use)):
        r = qenv(*args, cwd=shop3)
        check(f"qenv {label}: refused as a usage error",
              r.returncode == 2 and r.stderr.decode() == f"qenv: an empty argument isn't a folder\nusage: qenv {use}\n", r)
    got = vals(shop3)
    check("empty folder: the folder it runs in keeps its values",
          disp(shop3) in headers() and got.startswith("postgres://shop-1111|"), got)

    # 7: a folder a shell needs quoted. it's is a plain folder made a project, and
    # sub a repository inside it.
    its = os.path.join(T, "My Projects", "it's")
    sub = os.path.join(its, "sub")
    os.makedirs(its)
    out, code, _ = save("API_KEY", "unusual-key-5e5e", its, "-p")
    repo(sub)
    out2, code2, _ = save("API_KEY", "g-key-7a7a", PLAIN, "-g")
    r = qenv("rm", "API_KEY", cwd=sub)
    check("unusual path: rm's hint quotes the folder",
          code == 0 and code2 == 0 and r.returncode == 1 and
          r.stderr.decode() == f"qenv: {disp(sub)} has no API_KEY of its own · it comes from {disp(its)} "
          f"(qenv forget {carg(its)} API_KEY)\n" and "/My Projects/it'\\''s' API_KEY)\n" in r.stderr.decode(),
          (out, out2, r))
    os.rename(its, os.path.join(T, "My Projects", "renamed"))
    r = qenv("ls", "--all")
    hint = [line for line in r.stdout.decode().splitlines() if line.startswith(disp(its) + "  (")]
    check("unusual path: ls --all quotes the gone folder",
          hint == [f"{disp(its)}  (folder no longer exists · qenv mv {carg(its)} NEW_FOLDER, or qenv forget {carg(its)})"]
          and hint[0].endswith("/My Projects/it'\\''s')"), r)
    line = hint[0].split(", or ")[-1][:-1] if hint else "false"
    r = shell(line)
    check("unusual path: the hinted forget works in a shell",
          r.returncode == 0 and r.stderr.decode() == f"deleted API_KEY for {disp(its)}\n" and disp(its) not in headers(),
          (line, r))

    # A parent folder moved elsewhere, with a symlink left in its place. What was
    # saved before the move applies nowhere now, and ls --all flags it, even where
    # the folder, as it is now, has values of its own.
    code_dir, disk = os.path.join(T, "code"), os.path.join(T, "code-disk")
    app, web = os.path.join(code_dir, "app"), os.path.join(code_dir, "web")
    app_now, web_now = os.path.join(disk, "app"), os.path.join(disk, "web")
    repo(app)
    os.makedirs(web)
    out, code, _ = save("DATABASE_URL", "postgres://app-5555", app)
    out2, code2, _ = save("ACME_API_KEY", "web-key-8888-abcd", web, "-p")
    os.rename(code_dir, disk)
    os.symlink(disk, code_dir)
    out3, code3, _ = save("DATABASE_URL", "postgres://live-6666", app)  # through the symlink: saved for code-disk/app
    note = lambda f: f"{disp(f)}  (folder no longer exists · qenv mv {carg(f)} NEW_FOLDER, or qenv forget {carg(f)})"
    app_line, web_line = flagged(app), flagged(web)
    check("moved parent: ls --all flags what was saved before the move",
          code == code2 == code3 == 0 and app_line == note(app) and web_line == note(web) and disp(app_now) in headers(),
          (out, out2, out3, qenv("ls", "--all")))
    r = shell(app_line.split(", or ")[-1][:-1] if app_line else "false")
    got = vals(app)
    check("moved parent: the hinted forget deletes the old values, not the folder's own",
          r.returncode == 0 and r.stderr.decode() == f"deleted DATABASE_URL for {disp(app)}\n"
          and got.startswith("postgres://live-6666|"), (r, got))
    line = web_line.split(" · ")[1].split(", or ")[0].replace(" NEW_FOLDER", ' "$NEW"') if web_line else "false"
    r = shell(line, NEW=web)  # NEW through the symlink, as you'd type it
    got = vals(web)
    check("moved parent: the hinted mv moves the old values to where the folder is now",
          r.returncode == 0 and r.stderr.decode() == f"moved ACME_API_KEY from {disp(web)} to {disp(web_now)}\n"
          and got.split("|")[1] == "web-key-8888-abcd" and disp(app) not in headers() and disp(web) not in headers(),
          (line, r, got))
    r, r2 = qenv("forget", app), qenv("forget", web)
    check("moved parent: forget through the symlink reaches the folder where it is now",
          r.returncode == 0 and r.stderr.decode() == f"deleted DATABASE_URL for {disp(app_now)}\n" and
          r2.returncode == 0 and r2.stderr.decode() == f"deleted ACME_API_KEY for {disp(web_now)}\n", (r, r2))

    # $HOME a symlink to the real home folder: the shell expands a suggested ~/proj
    # to the link, while the values are saved under the real path.
    real_home, link_home = os.path.join(T, "real-home"), os.path.join(T, "link-home")
    proj = os.path.join(real_home, "proj")
    os.makedirs(proj)
    os.symlink(real_home, link_home)
    linked = {**os.environ, "HOME": link_home}
    out, code, _ = save("API_KEY", "home-key-9999-abcd", proj, "-p", env=linked)
    os.rename(proj, os.path.join(real_home, "proj-moved"))
    line = flagged(proj, linked)
    check("symlinked home: ls --all shows the gone folder under ~",
          code == 0 and line == "~/proj  (folder no longer exists · qenv mv ~/proj NEW_FOLDER, or qenv forget ~/proj)",
          (out, qenv("ls", "--all", env=linked)))
    r = shell(line.split(", or ")[-1][:-1] if line else "false", HOME=link_home)
    check("symlinked home: the hinted forget finds it through the link",
          r.returncode == 0 and r.stderr.decode() == "deleted API_KEY for ~/proj\n", r)

    # 8: what's left, from these cases and the ones above
    r = qenv("ls", "--all")
    want = ("global\n" + arow("API_KEY", "••••••••") + arow("DATABASE_URL", "••••••••0000") +
            arow("OPENROUTER_API_KEY", "••••••••77dc") + arow("PIN", "••••••••") +
            disp(acme) + "\n" + arow("ACME_API_KEY", "••••••••3f9a") +
            disp(shop3) + "\n" + arow("DATABASE_URL", "••••••••1111"))
    check("ls --all: every saved value, global first, then each folder",
          r.returncode == 0 and r.stdout.decode() == want and r.stderr == b"", r)

    if MACOS:
        # 9: the volume ignores case, so this is the same folder
        shop_case = os.path.join(T, "Case", "Shop")
        repo(shop_case)
        out, code, _ = save("DATABASE_URL", "postgres://case-3333", shop_case)
        got = vals(os.path.join(T, "case", "shop"))
        check("macOS: a differently-cased path is the same folder",
              code == 0 and got.startswith("postgres://case-3333|"), (out, got))

        # 10: ü typed as u and a combining mark is the same folder as the one ü
        muller = os.path.join(T, "Müller")
        repo(muller)
        out, code, _ = save("DATABASE_URL", "postgres://muller-4444", muller)
        got = vals(os.path.join(T, "Müller"))
        check("macOS: a decomposed umlaut is the same folder",
              code == 0 and got.startswith("postgres://muller-4444|"), (out, got))

    if DESKTOP:
        print("skip locked-keychain cases: in a desktop session they'd show macOS's unlock dialog")
    else:
        unlocked = b""
        if not MACOS:
            # A global value in a collection that stays unlocked (gnome-keyring's
            # in-memory "session" one), and api's own value for the same name in the
            # one that gets locked.
            def default_collection(name):
                subprocess.run(["busctl", "--user", "call", "org.freedesktop.secrets", "/org/freedesktop/secrets",
                                "org.freedesktop.Secret.Service", "SetAlias", "so", "default",
                                f"/org/freedesktop/secrets/collection/{name}"], check=True, capture_output=True)
            default_collection("session")
            out, code, _ = save("STRIPE_KEY", "sk-global-unlocked-1111", PLAIN, "-g")
            default_collection("login")
            out2, code2, _ = save("STRIPE_KEY", "sk-api-locked-2222", api)
            check("a global value outside the collection that gets locked: saved", code == code2 == 0, (out, out2))
            unlocked = b"export STRIPE_KEY='sk-global-unlocked-1111'\n"

        # Last, because the test keyring can't be unlocked again without a dialog.
        lock_keyring()
        t0 = time.time()
        r = qenv("env")
        check("qenv env on a locked keyring: silent, only what's unlocked, fast",
              r.returncode == 0 and r.stdout == unlocked and r.stderr == b"" and time.time() - t0 < 1, r)
        t0 = time.time()
        r = qenv("env", cwd=api)
        check("qenv env in a project on a locked keyring: silent, nothing loaded (not the global value "
              "for the project's locked one), fast",
              r.returncode == 0 and r.stdout == b"" and r.stderr == b"" and time.time() - t0 < 1, r)
        t0 = time.time()
        r = qenv("get", "PIN")
        took = time.time() - t0
        check(f"qenv get on a locked keyring with no display to ask on: fails cleanly ({took:.1f}s)",
              r.returncode == 1 and b"locked" in r.stderr and r.stdout == b"" and took < 5, r)

print()
print("ALL PASSED" if failures == 0 else f"{failures} FAILED")
sys.exit(1 if failures else 0)

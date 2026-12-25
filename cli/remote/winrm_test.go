package remote

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/masterzen/winrm"
)

// startFakeWinRM is an HTTPS WinRM service that lets anyone in and answers
// each command with two lines and exit status 3. It checks the requests a
// command takes; TestRunOnRealWinRM covers NTLM and its encryption.
func startFakeWinRM(t *testing.T, status int) (o WinRMOptions, commands func() []string) {
	t.Helper()
	return fakeWinRM(t, status, nil)
}

// fakeWinRM is startFakeWinRM with, if hold is set, a command that prints
// nothing and runs until it's told to stop, which closes hold.
func fakeWinRM(t *testing.T, status int, hold chan struct{}) (o WinRMOptions, commands func() []string) {
	t.Helper()
	old := winRMTransport
	winRMTransport = func() winrm.Transporter { return winrm.NewClientWithDial(nil) }
	t.Cleanup(func() { winRMTransport = old })
	const ns = `xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:a="http://schemas.xmlsoap.org/ws/2004/08/addressing" xmlns:w="http://schemas.dmtf.org/wbem/wsman/1/wsman.xsd" xmlns:rsp="http://schemas.microsoft.com/wbem/wsman/1/windows/shell"`
	var mu sync.Mutex
	var got []string
	receives := 0
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		req, body := string(raw), ""
		action := regexp.MustCompile(`Action[^>]*>([^<]*)<`).FindStringSubmatch(req)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case status != http.StatusOK:
			w.WriteHeader(status)
			return
		case strings.Contains(req, "transfer/Create"):
			body = `<rsp:Shell><rsp:ShellId>S1</rsp:ShellId></rsp:Shell><w:SelectorSet><w:Selector Name="ShellId">S1</w:Selector></w:SelectorSet>`
		case strings.Contains(req, "shell/Command<"):
			got = append(got, req)
			body = `<rsp:CommandResponse><rsp:CommandId>C1</rsp:CommandId></rsp:CommandResponse>`
		case strings.Contains(req, "shell/Send<"):
			data, _ := base64.StdEncoding.DecodeString(regexp.MustCompile(`Stream[^>]*>([^<]*)<`).FindStringSubmatch(req)[1])
			got = append(got, "stdin:"+string(data))
		case strings.Contains(req, "shell/Signal<"):
			if hold != nil {
				got = append(got, "stop")
				close(hold)
			}
		case strings.Contains(req, "shell/Receive<"):
			receives++
			if hold != nil {
				mu.Unlock()
				<-hold
				mu.Lock()
				body = `<rsp:ReceiveResponse><rsp:CommandState CommandId="C1" State="http://schemas.microsoft.com/wbem/wsman/1/windows/shell/CommandState/Done"><rsp:ExitCode>0</rsp:ExitCode></rsp:CommandState></rsp:ReceiveResponse>`
				break
			}
			if receives == 1 {
				body = `<rsp:ReceiveResponse><rsp:Stream Name="stdout" CommandId="C1">` + b64("one\r\ntw") + `</rsp:Stream><rsp:CommandState CommandId="C1" State="http://schemas.microsoft.com/wbem/wsman/1/windows/shell/CommandState/Running"/></rsp:ReceiveResponse>`
				break
			}
			body = `<rsp:ReceiveResponse><rsp:Stream Name="stdout" CommandId="C1">` + b64("o\r\n") + `</rsp:Stream><rsp:CommandState CommandId="C1" State="http://schemas.microsoft.com/wbem/wsman/1/windows/shell/CommandState/Done"><rsp:ExitCode>3</rsp:ExitCode></rsp:CommandState></rsp:ReceiveResponse>`
		}
		w.Header().Set("Content-Type", "application/soap+xml;charset=UTF-8")
		_, _ = fmt.Fprintf(w, `<s:Envelope %s><s:Header><a:Action>%sResponse</a:Action></s:Header><s:Body>%s</s:Body></s:Envelope>`, ns, action[1], body)
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	return WinRMOptions{User: "Administrator", Password: "secret", Port: port, TLS: true, CACert: ca, Timeout: 5 * time.Second},
		func() []string {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(got)
		}
}

func TestWinRMRun(t *testing.T) {
	o, commands := startFakeWinRM(t, http.StatusOK)
	var lines []string
	result := WinRMRunner{Options: o}.Run(context.Background(), Target{Host: "127.0.0.1"}, "some-command", SSHOptions{
		OnOutput: func(line string) { lines = append(lines, line) },
	})
	if result.ExitCode != 3 || result.Reason != "" || result.Stdout != "one\r\ntwo\r\n" {
		t.Errorf("result = %+v", result)
	}
	if want := []string{"one", "two"}; !slices.Equal(lines, want) {
		t.Errorf("lines = %q, want %q", lines, want)
	}
	if got := commands(); len(got) != 1 || !strings.Contains(got[0], "some-command") {
		t.Errorf("commands = %q", got)
	}
}

// TestWinRMInput checks that input arrives whole, in messages that aren't too
// big for WinRM.
func TestWinRMInput(t *testing.T) {
	o, got := startFakeWinRM(t, http.StatusOK)
	input := strings.Repeat("0123456789", 25_000)
	WinRMRunner{Options: o}.Run(context.Background(), Target{Host: "127.0.0.1"}, "x", SSHOptions{Stdin: []byte(input)})
	arrived, messages := "", 0
	for _, m := range got() {
		if data, ok := strings.CutPrefix(m, "stdin:"); ok {
			arrived += data
			messages++
		}
	}
	if arrived != input || messages != 3 {
		t.Errorf("%d bytes arrived in %d messages, want %d in 3", len(arrived), messages, len(input))
	}
}

func TestWinRMInterrupted(t *testing.T) {
	o, got := fakeWinRM(t, http.StatusOK, make(chan struct{}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(200*time.Millisecond, cancel)
	result := WinRMRunner{Options: o}.Run(ctx, Target{Host: "127.0.0.1"}, "x", SSHOptions{})
	if result.ExitCode == 0 || result.Reason != "" || result.MayBeRunning {
		t.Errorf("result = %+v", result)
	}
	if n := len(slices.DeleteFunc(got(), func(m string) bool { return m != "stop" })); n != 1 {
		t.Errorf("told the command to stop %d times, want once", n)
	}
}

func TestWinRMFailures(t *testing.T) {
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := closed.Addr().(*net.TCPAddr).Port
	_ = closed.Close()
	refused := WinRMOptions{User: "Administrator", Password: "secret", Port: closedPort, Timeout: 5 * time.Second}
	badLogin, _ := startFakeWinRM(t, http.StatusUnauthorized)
	unknownCA, _ := startFakeWinRM(t, http.StatusOK)
	unknownCA.CACert = nil
	for name, tc := range map[string]struct {
		o      WinRMOptions
		reason string
		wants  []string
	}{
		"nothing listening": {refused, ReasonRefused, []string{strconv.Itoa(closedPort), "Enable-PSRemoting", "--winrm-port"}},
		"bad login":         {badLogin, ReasonAuth, []string{"Administrator", "password", `DOMAIN\user`}},
		"unknown CA":        {unknownCA, ReasonCertificate, []string{"--winrm-ca-file"}},
	} {
		t.Run(name, func(t *testing.T) {
			result := WinRMRunner{Options: tc.o}.Run(context.Background(), Target{Host: "127.0.0.1"}, "x", SSHOptions{})
			if result.Reason != tc.reason || result.ExitCode == 0 {
				t.Errorf("Reason = %q, want %q: %+v", result.Reason, tc.reason, result)
			}
			wantAll(t, "the error", result.Error+"\n"+result.Hint, tc.wants...)
			if strings.Contains(result.Error+result.Hint, "secret") {
				t.Errorf("the error shows the password: %+v", result)
			}
		})
	}
}

// TestWinRMRefusesPlaintext has a host that accepts any login, as one can that
// doesn't know the password, and answers without encryption. Believing it
// would let it make up what the command printed.
func TestWinRMRefusesPlaintext(t *testing.T) {
	// An NTLM challenge (MS-NLMP 2.2.1.2) that offers 128-bit sealing, and has
	// only the end marker in its target information.
	challenge := []byte("NTLMSSP\x00")
	challenge = binary.LittleEndian.AppendUint32(challenge, 2)
	challenge = append(challenge, 0, 0, 0, 0, 56, 0, 0, 0) // no target name
	challenge = binary.LittleEndian.AppendUint32(challenge, 0xe28a8235)
	challenge = append(challenge, "12345678"...)
	challenge = append(challenge, make([]byte, 8)...)
	challenge = append(challenge, 4, 0, 4, 0, 56, 0, 0, 0)
	challenge = append(challenge, 10, 0, 0, 0, 0, 0, 0, 15)
	challenge = append(challenge, 0, 0, 0, 0)

	var mu sync.Mutex
	sealed := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		token, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(r.Header.Get("Authorization"), "Negotiate "))
		if bytes.Contains(token, []byte("NTLMSSP\x00\x01")) {
			w.Header().Set("WWW-Authenticate", "Negotiate "+base64.StdEncoding.EncodeToString(challenge))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if len(token) > 0 {
			return
		}
		mu.Lock()
		sealed++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/soap+xml;charset=UTF-8")
		_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:a="http://schemas.xmlsoap.org/ws/2004/08/addressing" xmlns:w="http://schemas.dmtf.org/wbem/wsman/1/wsman.xsd"><s:Header><a:Action>http://schemas.xmlsoap.org/ws/2004/09/transfer/CreateResponse</a:Action></s:Header><s:Body><w:SelectorSet><w:Selector Name="ShellId">S1</w:Selector></w:SelectorSet></s:Body></s:Envelope>`)
	}))
	defer srv.Close()
	o := WinRMOptions{User: "Administrator", Password: "secret", Port: srv.Listener.Addr().(*net.TCPAddr).Port, Timeout: 5 * time.Second}
	result := WinRMRunner{Options: o}.Run(context.Background(), Target{Host: "127.0.0.1"}, "x", SSHOptions{})
	mu.Lock()
	defer mu.Unlock()
	// One request is the one to start a shell. A second means that its answer
	// was believed.
	if sealed != 1 || result.Reason != ReasonSession {
		t.Errorf("the host got %d requests after the login, want 1: %+v", sealed, result)
	}
}

// TestRunOnRealWinRM runs against the Windows host that CINC_TEST_WINRM_HOST
// names. CI sets one up; nothing else can check NTLM and its encryption.
func TestRunOnRealWinRM(t *testing.T) {
	host := os.Getenv("CINC_TEST_WINRM_HOST")
	if host == "" {
		t.Skip("CINC_TEST_WINRM_HOST isn't set")
	}
	good := WinRMOptions{User: os.Getenv("CINC_TEST_WINRM_USER"), Password: os.Getenv("CINC_TEST_WINRM_PASSWORD")}
	secure := good
	secure.TLS, secure.SkipVerify = true, true
	for name, o := range map[string]WinRMOptions{"HTTP": good, "HTTPS": secure} {
		t.Run(name, func(t *testing.T) {
			var lines []string
			result := WinRMRunner{Options: o}.Run(context.Background(), Target{Host: host},
				`cmd /c "echo one& echo two& echo three 1>&2& exit 7"`,
				SSHOptions{OnOutput: func(line string) { lines = append(lines, strings.TrimSpace(line)) }})
			slices.Sort(lines)
			if result.ExitCode != 7 || !slices.Equal(lines, []string{"one", "three", "two"}) {
				t.Errorf("lines = %q, result = %+v", lines, result)
			}

			// Nothing is installed there, so this shows that the real command
			// line survives the trip and fails as it should.
			result = WinRMRunner{Options: o}.Run(context.Background(), Target{Host: host}, CincClientCommand(true, false), SSHOptions{})
			if result.ExitCode != 127 || result.Reason != "" || !strings.Contains(result.Stderr, "not installed") {
				t.Errorf("running a Cinc Client that isn't installed: %+v", result)
			}

			wrong := o
			wrong.Password = "not-the-password"
			if result = (WinRMRunner{Options: wrong}).Run(context.Background(), Target{Host: host}, "ver", SSHOptions{}); result.Reason != ReasonAuth {
				t.Errorf("Reason with a wrong password = %q, want %q: %+v", result.Reason, ReasonAuth, result)
			}
		})
	}
	t.Run("bootstrap check", func(t *testing.T) {
		result := WinRMRunner{Options: good}.Run(context.Background(), Target{Host: host}, WindowsBootstrapCheck(), SSHOptions{})
		if result.ExitCode != 0 || len(MissingFromCheck(result.Stdout)) > 0 || result.Stderr != "" {
			t.Errorf("result = %+v", result)
		}
	})
	// The test runs on the host itself, as a user of its own.
	t.Run("unsafe folders", func(t *testing.T) {
		dir := t.TempDir()
		unsafe := func(deep string) string {
			t.Helper()
			r := WinRMRunner{Options: good}.Run(context.Background(), Target{Host: host},
				powershell("$ProgressPreference = 'SilentlyContinue'\n"+testUnsafe+"Test-Unsafe "+psQuote(dir)+" "+deep), SSHOptions{})
			if r.ExitCode != 0 || r.Stderr != "" {
				t.Fatalf("result = %+v", r)
			}
			return strings.TrimSpace(r.Stdout)
		}
		run := func(name string, args ...string) {
			t.Helper()
			if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
				t.Fatalf("%s %v: %v\n%s", name, args, err, out)
			}
		}
		file := filepath.Join(dir, "client.d", "x.rb")
		if err := errors.Join(os.Mkdir(filepath.Dir(file), 0o700), os.WriteFile(file, nil, 0o600)); err != nil {
			t.Fatal(err)
		}
		run("icacls", dir, "/setowner", "*S-1-5-32-544", "/T")
		run("icacls", dir, "/reset")
		run("icacls", dir, "/inheritance:r", "/grant:r", "*S-1-5-32-544:(OI)(CI)F")
		run("icacls", filepath.Join(dir, "*"), "/reset", "/T")
		if got := unsafe("$true"); got != "False" {
			t.Errorf("a folder only administrators can change: %s", got)
		}
		run("icacls", file, "/grant", "*S-1-5-32-545:M")
		if got := unsafe("$true"); got != "True" {
			t.Errorf("a file that users can change: %s", got)
		}
		run("icacls", file, "/reset")
		run("icacls", file, "/setowner", "*S-1-5-32-545")
		if got := unsafe("$true"); got != "True" {
			t.Errorf("a file that a user owns: %s", got)
		}
		run("icacls", file, "/setowner", "*S-1-5-32-544")
		run("cmd", "/c", "mklink", "/J", filepath.Join(dir, "link"), os.TempDir())
		if got := unsafe("$false"); got != "True" {
			t.Errorf("a link: %s", got)
		}
	})
	t.Run("script on stdin", func(t *testing.T) {
		const odd = "it's \u2018odd\u2019 $(x) é\n\"line 2\""
		start := time.Now()
		result := WinRMRunner{Options: good}.Run(context.Background(), Target{Host: host}, WindowsBootstrapExec, SSHOptions{
			Stdin: WindowsBootstrapStdin(readLine("key")+"\nif ($key -ceq "+psQuote(odd)+") { exit 7 }; exit 8", odd),
		})
		if result.ExitCode != 7 || result.Stderr != "" {
			t.Errorf("result = %+v", result)
		}
		if took := time.Since(start); took > 30*time.Second {
			t.Errorf("took %s", took)
		}
	})
	t.Run("interrupt", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		time.AfterFunc(8*time.Second, cancel)
		start := time.Now()
		result := WinRMRunner{Options: good}.Run(ctx, Target{Host: host}, powershell("ping.exe -n 120 127.0.0.77 | Out-Null"), SSHOptions{})
		if result.ExitCode == 0 || result.Reason != "" || result.MayBeRunning {
			t.Errorf("result = %+v", result)
		}
		if took := time.Since(start); took > 40*time.Second {
			t.Errorf("took %s", took)
		}
		left := WinRMRunner{Options: good}.Run(context.Background(), Target{Host: host},
			powershell("@(Get-CimInstance Win32_Process | Where-Object { $_.CommandLine -like '*127.0.0.77*' -and $_.Name -eq 'PING.EXE' }).Count"), SSHOptions{})
		if strings.TrimSpace(left.Stdout) != "0" {
			t.Errorf("the command is still running after it was interrupted: %+v", left)
		}
	})
	t.Run("a certificate nobody vouches for", func(t *testing.T) {
		o := secure
		o.SkipVerify = false
		if result := (WinRMRunner{Options: o}).Run(context.Background(), Target{Host: host}, "ver", SSHOptions{}); result.Reason != ReasonCertificate {
			t.Errorf("Reason = %q, want %q: %+v", result.Reason, ReasonCertificate, result)
		}
	})
}

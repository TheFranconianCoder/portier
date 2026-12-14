//go:build windows

package platform

import (
	"context"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"github.com/TheFranconianCoder/portier/internal/config"
)

const taskName = "Portier"

// Install writes a hidden per-user logon task. The daemon runs directly under
// the task so Task Scheduler can restart a crash and end the process tree on
// request. No admin rights and no shortcut are involved.
func Install(exe, configPath string) error {
	base, err := dataDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		return err
	}
	if configPath == "" {
		configPath, err = config.DefaultPath()
		if err != nil {
			return err
		}
	}
	configPath, err = filepath.Abs(configPath)
	if err != nil {
		return err
	}
	xmlPath := filepath.Join(base, "portier-task.xml")

	taskXML := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo><Description>Portier local app proxy</Description></RegistrationInfo>
  <Triggers><LogonTrigger><Enabled>true</Enabled><UserId>%s</UserId></LogonTrigger></Triggers>
  <Principals><Principal id="Author"><UserId>%s</UserId><LogonType>InteractiveToken</LogonType><RunLevel>LeastPrivilege</RunLevel></Principal></Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>true</StartWhenAvailable>
    <RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <Hidden>true</Hidden>
    <RunOnlyIfIdle>false</RunOnlyIfIdle>
    <WakeToRun>false</WakeToRun>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Priority>7</Priority>
    <RestartOnFailure><Interval>PT1M</Interval><Count>3</Count></RestartOnFailure>
  </Settings>
  <Actions Context="Author"><Exec><Command>%s</Command><Arguments>%s</Arguments></Exec></Actions>
</Task>
`, xmlEscape(currentUser()), xmlEscape(currentUser()), xmlEscape(exe), xmlEscape(`serve --config "`+configPath+`"`))
	if err := writeUTF16(xmlPath, taskXML); err != nil {
		return err
	}
	_ = run("schtasks", "/End", "/TN", taskName)
	if err := run("schtasks", "/Create", "/TN", taskName, "/XML", xmlPath, "/F"); err != nil {
		return fmt.Errorf("task file written to %s, but schtasks failed: %w", xmlPath, err)
	}
	// Start it now; the logon trigger covers the next session.
	_ = run("schtasks", "/Run", "/TN", taskName)
	return nil
}

// Uninstall deletes the task.
func Uninstall() error {
	_ = run("schtasks", "/Delete", "/TN", taskName, "/F")
	base, err := dataDir()
	if err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(base, "portier-task.xml"))
	return nil
}

// Restart ends and starts the task.
func Restart() error {
	_ = run("schtasks", "/End", "/TN", taskName)
	return run("schtasks", "/Run", "/TN", taskName)
}

// Installed reports whether the task exists.
func Installed() (bool, string) {
	err := exec.CommandContext(context.Background(), "schtasks", "/Query", "/TN", taskName).Run()
	base, _ := dataDir()
	return err == nil, filepath.Join(base, "portier-task.xml")
}

func dataDir() (string, error) {
	if base := os.Getenv("LOCALAPPDATA"); base != "" {
		return filepath.Join(base, "portier"), nil
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "portier"), nil
}

func currentUser() string {
	domain := strings.TrimSpace(os.Getenv("USERDOMAIN"))
	name := strings.TrimSpace(os.Getenv("USERNAME"))
	if name != "" {
		if domain != "" {
			return domain + `\` + name
		}
		return name
	}
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return ""
}

func xmlEscape(s string) string {
	var buf strings.Builder
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

func writeUTF16(path, s string) error {
	units := utf16.Encode([]rune(s))
	buf := make([]byte, 2+len(units)*2)
	buf[0], buf[1] = 0xff, 0xfe
	for i, unit := range units {
		binary.LittleEndian.PutUint16(buf[2+i*2:], unit)
	}
	return os.WriteFile(path, buf, 0o600)
}

func run(name string, args ...string) error {
	out, err := exec.CommandContext(context.Background(), name, args...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, msg)
		}
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

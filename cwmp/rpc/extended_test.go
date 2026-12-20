package rpc

import (
	"strings"
	"testing"
)

func TestMarshalScheduleInform(t *testing.T) {
	data, err := MarshalScheduleInform("1", "urn:dslforum-org:cwmp-1-2", &ScheduleInformRequest{
		DelaySeconds: 300, CommandKey: "sched-1",
	})
	if err != nil {
		t.Fatalf("MarshalScheduleInform() error = %v", err)
	}
	s := string(data)
	for _, want := range []string{"<cwmp:ScheduleInform>", "<DelaySeconds>300</DelaySeconds>", "<CommandKey>sched-1</CommandKey>"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q", want)
		}
	}
	if _, err := MarshalScheduleInform("1", "ns", &ScheduleInformRequest{DelaySeconds: 0}); err == nil {
		t.Error("zero delay must error")
	}
}

func TestMarshalScheduleDownload(t *testing.T) {
	req := &ScheduleDownloadRequest{
		FileType: "1 Firmware Upgrade Image",
		URL:      "https://firmware.example/img.bin",
		TimeWindows: []TimeWindow{
			{WindowStart: 3600, WindowEnd: 7200, WindowMode: "1 At Any Time Within Time Window", MaxRetries: 2},
		},
	}
	data, err := MarshalScheduleDownload("1", "urn:dslforum-org:cwmp-1-2", req)
	if err != nil {
		t.Fatalf("MarshalScheduleDownload() error = %v", err)
	}
	s := string(data)
	for _, want := range []string{
		"<cwmp:ScheduleDownload>",
		"<WindowStart>3600</WindowStart>",
		"<WindowEnd>7200</WindowEnd>",
		"cwmp:TimeWindowStruct[1]",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q", want)
		}
	}

	req.TimeWindows = nil
	if _, err := MarshalScheduleDownload("1", "ns", req); err == nil {
		t.Error("no windows must error")
	}
	req.TimeWindows = []TimeWindow{{WindowStart: 100, WindowEnd: 50}}
	if _, err := MarshalScheduleDownload("1", "ns", req); err == nil {
		t.Error("inverted window must error")
	}
	req.TimeWindows = []TimeWindow{{}, {}, {}}
	if _, err := MarshalScheduleDownload("1", "ns", req); err == nil {
		t.Error("three windows must error")
	}
}

func TestMarshalChangeDUState(t *testing.T) {
	data, err := MarshalChangeDUState("1", "urn:dslforum-org:cwmp-1-2", &ChangeDUStateRequest{
		CommandKey: "du-1",
		Operations: []DUStateOperation{
			{Operation: "install", URL: "https://sw.example/app.du", UUID: "u-1", ExecutionEnvRef: "Device.SoftwareModules.ExecEnv.1"},
			{Operation: "update", UUID: "u-2", Version: "2.0"},
			{Operation: "uninstall", UUID: "u-3"},
		},
	})
	if err != nil {
		t.Fatalf("MarshalChangeDUState() error = %v", err)
	}
	s := string(data)
	for _, want := range []string{
		"<cwmp:ChangeDUState>",
		`<Operations xsi:type="cwmp:InstallOpStruct"><URL>https://sw.example/app.du</URL><UUID>u-1</UUID>`,
		`<Operations xsi:type="cwmp:UpdateOpStruct"><UUID>u-2</UUID><Version>2.0</Version>`,
		`<Operations xsi:type="cwmp:UninstallOpStruct"><UUID>u-3</UUID>`,
		"</Operations><CommandKey>du-1</CommandKey>",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
	// cwmp-1-2.xsd has no array wrapper or bare *OpStruct elements;
	// real CPEs reject a request shaped that way.
	for _, bad := range []string{"arrayType", "<InstallOpStruct>", "<UninstallOpStruct>"} {
		if strings.Contains(s, bad) {
			t.Errorf("unexpected %q in\n%s", bad, s)
		}
	}
	if n := strings.Count(s, "<Operations "); n != 3 {
		t.Errorf("want one Operations element per operation, got %d", n)
	}

	if _, err := MarshalChangeDUState("1", "ns", &ChangeDUStateRequest{}); err == nil {
		t.Error("empty operations must error")
	}
	if _, err := MarshalChangeDUState("1", "ns", &ChangeDUStateRequest{
		Operations: []DUStateOperation{{Operation: "sideload"}},
	}); err == nil {
		t.Error("unknown operation must error")
	}
	if _, err := MarshalChangeDUState("1", "ns", &ChangeDUStateRequest{
		Operations: []DUStateOperation{{Operation: "install"}},
	}); err == nil {
		t.Error("install without url must error")
	}
}

func TestParseDUStateChangeComplete(t *testing.T) {
	inner := `<Results soap-enc:arrayType="cwmp:OpResultStruct[2]">
		<OpResultStruct>
			<UUID>u-1</UUID>
			<DeploymentUnitRef>Device.SoftwareModules.DeploymentUnit.1</DeploymentUnitRef>
			<Version>1.0</Version>
			<CurrentState>Installed</CurrentState>
			<Resolved>1</Resolved>
			<StartTime>2026-08-15T00:00:00Z</StartTime>
			<CompleteTime>2026-08-15T00:00:10Z</CompleteTime>
			<Fault><FaultStruct><FaultCode>0</FaultCode><FaultString></FaultString></FaultStruct></Fault>
		</OpResultStruct>
		<OpResultStruct>
			<UUID>u-2</UUID>
			<Fault><FaultStruct><FaultCode>9017</FaultCode><FaultString>Install failure</FaultString></FaultStruct></Fault>
		</OpResultStruct>
	</Results>
	<CommandKey>abcdef</CommandKey>`

	report, err := ParseDUStateChangeComplete([]byte(inner))
	if err != nil {
		t.Fatalf("ParseDUStateChangeComplete() error = %v", err)
	}
	if report.CommandKey != "abcdef" || len(report.Results) != 2 {
		t.Fatalf("report = %+v", report)
	}
	if !report.Results[0].Resolved || report.Results[0].CurrentState != "Installed" {
		t.Errorf("result[0] = %+v", report.Results[0])
	}
	code, msg := report.AnyFault()
	if code != 9017 || msg != "Install failure" {
		t.Errorf("AnyFault = %d %q", code, msg)
	}
}

func TestParseRequestDownload(t *testing.T) {
	inner := `<FileType>1 Firmware Upgrade Image</FileType>
	<FileTypeArg soap-enc:arrayType="cwmp:ArgStruct[1]">
		<ArgStruct><Name>Version</Name><Value>9.9.9</Value></ArgStruct>
	</FileTypeArg>`
	req, err := ParseRequestDownload([]byte(inner))
	if err != nil {
		t.Fatalf("ParseRequestDownload() error = %v", err)
	}
	if req.FileType != "1 Firmware Upgrade Image" || req.FileTypeArgs["Version"] != "9.9.9" {
		t.Errorf("req = %+v", req)
	}
}

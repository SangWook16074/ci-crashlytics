package procfs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseStatCommWithSpacesAndParens(t *testing.T) {
	ps, err := ParseStat([]byte("1234 (my (weird) proc) S 1 1234 1234 0 -1 4194304 100 0 0 0 250 50 0 0 20 0 1 0 100 1000 200 18446744073709551615"))
	if err != nil {
		t.Fatal(err)
	}
	if ps.PID != 1234 || ps.Comm != "my (weird) proc" || ps.PPID != 1 || ps.UTimeTicks != 250 || ps.STimeTicks != 50 {
		t.Fatalf("got %+v", ps)
	}
}

func TestParsePSI(t *testing.T) {
	p, err := ParsePSI([]byte("some avg10=12.50 avg60=3.00 avg300=1.00 total=123456\nfull avg10=4.25 avg60=1.00 avg300=0.10 total=6543\n"))
	if err != nil || p.SomeAvg10 != 12.5 || p.FullAvg10 != 4.25 || p.SomeTotal != 123456 {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := ParsePSI([]byte("garbage")); err == nil {
		t.Fatal("expected error")
	}
}

func TestParseProcCgroup(t *testing.T) {
	v, p, _ := ParseProcCgroup([]byte("0::/system.slice/actions.runner.service\n"))
	if v != 2 || p != "/system.slice/actions.runner.service" {
		t.Fatal(v, p)
	}
	v, _, _ = ParseProcCgroup([]byte("12:memory:/docker/abc\n11:cpu:/docker/abc\n"))
	if v != 1 {
		t.Fatal(v)
	}
}

func write(t *testing.T, path, s string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFixtureFS(t *testing.T) {
	root := t.TempDir()
	fs := FS{Proc: filepath.Join(root, "proc"), Cgroup: filepath.Join(root, "cg")}
	write(t, fs.Proc+"/meminfo", "MemTotal:       16000000 kB\nMemFree:          100000 kB\nMemAvailable:     400000 kB\nSwapTotal: 0 kB\nSwapFree: 0 kB\nShmem: 1000 kB\n")
	write(t, fs.Proc+"/vmstat", "nr_free_pages 1\noom_kill 3\n")
	write(t, fs.Cgroup+"/job/memory.current", "1073741824\n")
	write(t, fs.Cgroup+"/job/memory.max", "2147483648\n")
	write(t, fs.Cgroup+"/job/memory.events", "low 0\nhigh 0\nmax 12\noom 2\noom_kill 1\n")
	write(t, fs.Cgroup+"/job/memory.stat", "anon 900000000\nfile 100000000\n")
	write(t, fs.Proc+"/42/stat", "42 (java) S 1 42 42 0 -1 0 0 0 0 0 10 5 0 0 20 0 1 0 1 1 512000 1")
	write(t, fs.Proc+"/42/status", "Name:\tjava\nVmRSS:\t  2048000 kB\n")
	write(t, fs.Proc+"/42/oom_score", "700\n")
	write(t, fs.Proc+"/42/oom_score_adj", "0\n")
	write(t, fs.Proc+"/42/cmdline", "java\x00-Xmx4g\x00-cp\x00/secret/path\x00org.gradle.launcher.daemon.bootstrap.GradleDaemon\x00--token=abc\x00")

	mi, err := fs.MemInfo()
	if err != nil || mi.AvailableKB != 400000 || mi.UsedPct() < 97 {
		t.Fatalf("%+v %v", mi, err)
	}
	if v, err := fs.VMStatOOMKill(); err != nil || v != 3 {
		t.Fatal(v, err)
	}
	if p, ok := fs.FindMemoryCgroup("/job/child"); !ok || p != "/job" {
		t.Fatal(p, ok)
	}
	cg, err := fs.CgroupMem("/job")
	if err != nil || cg.MaxBytes != 2147483648 || cg.Events.OOMKill != 1 || cg.Events.OOM != 2 || cg.UsedPct() != 50 {
		t.Fatalf("%+v %v", cg, err)
	}
	ps, err := fs.ReadProc("42")
	if err != nil || ps.RSSKB != 2048000 || ps.OOMScore != 700 {
		t.Fatalf("%+v %v", ps, err)
	}
	pids, _ := fs.PIDs()
	if len(pids) != 1 || pids[0] != "42" {
		t.Fatal(pids)
	}
}

func TestParseKernelOOM(t *testing.T) {
	log := `[ 1200.100000] java invoked oom-killer: gfp_mask=0x140cca(GFP_HIGHUSER_MOVABLE|__GFP_COMP), order=0, oom_score_adj=0
[ 1200.100100] oom-kill:constraint=CONSTRAINT_NONE,nodemask=(null),cpuset=/,mems_allowed=0,global_oom,task_memcg=/system.slice/runner.service,task=java,pid=4242,uid=1001
[ 1200.100200] Out of memory: Killed process 4242 (java) total-vm:9000000kB, anon-rss:7000000kB, file-rss:0kB, shmem-rss:0kB, UID:1001 pgtables:15000kB oom_score_adj:0
[ 1300.000000] stress invoked oom-killer: gfp_mask=0xcc0(GFP_KERNEL), order=0, oom_score_adj=0
[ 1300.000100] oom-kill:constraint=CONSTRAINT_MEMCG,nodemask=(null),cpuset=abc,mems_allowed=0,oom_memcg=/docker/abc,task_memcg=/docker/abc,task=stress,pid=77,uid=0
[ 1300.000200] Memory cgroup out of memory: Killed process 77 (stress) total-vm:300000kB, anon-rss:260000kB, file-rss:0kB, shmem-rss:0kB, UID:0 pgtables:600kB oom_score_adj:0
`
	ks := ParseKernelOOM(log)
	if len(ks) != 2 {
		t.Fatalf("got %d: %+v", len(ks), ks)
	}
	if ks[0].PID != "4242" || ks[0].Name != "java" || ks[0].Scope != "global" || ks[0].Constraint != "CONSTRAINT_NONE" || ks[0].AnonRSSKB != "7000000" || ks[0].Invoker != "java" {
		t.Fatalf("%+v", ks[0])
	}
	if ks[1].Scope != "memcg" || ks[1].MemCG != "/docker/abc" || ks[1].Name != "stress" {
		t.Fatalf("%+v", ks[1])
	}
}

func TestReadProcLightRSSFromStat(t *testing.T) {
	root := t.TempDir()
	fs := FS{Proc: root}
	write(t, root+"/7/stat", "7 (node) R 1 7 7 0 -1 0 0 0 0 0 1 1 0 0 20 0 1 0 1 1 1000 18446744073709551615")
	ps, err := fs.ReadProcLight("7")
	want := uint64(1000 * os.Getpagesize() / 1024)
	if err != nil || ps.RSSKB != want || ps.Comm != "node" {
		t.Fatalf("%+v want rss %d", ps, want)
	}
}

#!/usr/bin/env python3
"""Apply one controlled defect to a copy of slab_quarantine_gate.go.

Each mutation re-introduces one of the three root-cause classes called out in
the task brief (cross-CPU attribution, duplicate-release evidence/termination,
cooldown return timing) plus the original quarantine-alias leak. The
mutation_repro.sh harness asserts that the real test/load suite catches every
mutation.
"""
import pathlib
import sys

mode = sys.argv[1]
path = pathlib.Path(sys.argv[2])
source = path.read_text()


def replace_once(old: str, new: str) -> None:
    global source
    if old not in source:
        raise SystemExit(f"mutation {mode}: anchor not found:\n{old[:120]}")
    source = source.replace(old, new, 1)


if mode == "attribution":
    # Cross-CPU release is recorded under the allocating CPU: the Free-time
    # CPU update is dropped and the queue key keeps the object's old CPU.
    replace_once(
        "\t\tobj.state = ObjectQuarantined\n\t\tobj.cpu = cpu\n\t\tobj.releaseSeq++",
        "\t\tobj.state = ObjectQuarantined\n\t\tobj.releaseSeq++",
    )
    replace_once(
        "key := queueKey{class: obj.class, cpu: cpu}",
        "key := queueKey{class: obj.class, cpu: obj.cpu}",
    )
elif mode == "doublefree":
    # Second release is still reported as ErrDoubleFree but the gate no longer
    # terminates, so the quarantine trail is not sealed for comparison.
    replace_once(
        "\t\tg.counters.DoubleFrees++\n\t\tg.terminated = true\n\t\treturn ErrDoubleFree",
        "\t\tg.counters.DoubleFrees++\n\t\tg.terminated = false\n\t\treturn ErrDoubleFree",
    )
elif mode == "cooldown":
    # Drain ignores the cooldown gate and returns the head batch immediately
    # (return timing defect: protected objects come back too early).
    replace_once(
        "if head != nil && cooldownElapsedLocked(head.freedTick, now, g.cfg.CooldownTicks) {",
        "if head != nil {",
    )
elif mode == "isolation":
    # Allocation pulls straight from the quarantine queue head: a released
    # block is handed to the next allocator (the dangling-reference bug).
    anchor = (
        "\tkey := queueKey{class: class, cpu: cpu}\n"
        "\tif free := g.freeLists[key]; len(free) > 0 {"
    )
    injected = (
        "\tkey := queueKey{class: class, cpu: cpu}\n"
        "\tif quar := g.queues[key]; len(quar) > 0 {\n"
        "\t\tleaked := quar[0]\n"
        "\t\tg.queues[key] = quar[1:]\n"
        "\t\tleakedObj := g.objects[leaked]\n"
        "\t\tleakedObj.state = ObjectLive\n"
        "\t\tleakedObj.cpu = cpu\n"
        "\t\tg.counters.Allocs++\n"
        "\t\treturn leaked, nil\n"
        "\t}\n"
        "\tif free := g.freeLists[key]; len(free) > 0 {"
    )
    replace_once(anchor, injected)
else:
    raise SystemExit(f"unknown mutation mode: {mode}")

path.write_text(source)
print(f"applied mutation: {mode} -> {path}")

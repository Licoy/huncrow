package gitx

import (
	"errors"
	"strings"
)

func readRebaseDetails(fsys operationFS, dir string) (Operation, string, error) {
	op := Operation{Kind: OpRebase}
	if dir == "rebase-merge" {
		var err error
		op.Interactive, err = fsys.marker(dir + "/interactive")
		if err != nil {
			return op, "", err
		}
		if op.Interactive {
			op.Stopped, err = rebaseEditStop(fsys)
			if err != nil {
				return op, "", err
			}
		}
	}
	return readRebaseProgress(fsys, dir, op)
}

func readRebaseProgress(fsys operationFS, dir string, op Operation) (Operation, string, error) {
	stepFile, totalFile, commitFile := "next", "last", "original-commit"
	if dir == "rebase-merge" {
		stepFile, totalFile, commitFile = "msgnum", "end", "stopped-sha"
	}
	head, headErr := fsys.readFile(dir + "/head-name")
	onto, ontoErr := fsys.readFile(dir + "/onto")
	step, stepErr := fsys.readFile(dir + "/" + stepFile)
	total, totalErr := fsys.readFile(dir + "/" + totalFile)
	commit, commitErr := fsys.readFile(dir + "/" + commitFile)
	if err := errors.Join(headErr, ontoErr, stepErr, totalErr, commitErr); err != nil {
		return op, "", err
	}
	if commit == "" {
		commit, commitErr = fsys.readFile("REBASE_HEAD")
	}
	op.Head, _ = strings.CutPrefix(strings.TrimSpace(head), localBranchPrefix)
	if op.Head == "detached HEAD" {
		op.Head = ""
	}
	op.Onto = strings.TrimSpace(onto)
	op.Step, stepErr = operationCount(step)
	op.Total, totalErr = operationCount(total)
	return op, commit, errors.Join(commitErr, stepErr, totalErr)
}

func rebaseEditStop(fsys operationFS) (bool, error) {
	amend, err := fsys.marker("rebase-merge/amend")
	if err != nil || !amend {
		return false, err
	}
	done, err := fsys.readFile("rebase-merge/done")
	done = strings.TrimSpace(done)
	last := done[strings.LastIndexByte(done, '\n')+1:]
	fields := strings.Fields(last)
	return len(fields) > 0 && (fields[0] == "edit" || fields[0] == "e"), err
}

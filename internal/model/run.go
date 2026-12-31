package model

import (
	"strconv"

	"go.asvdev.tech/herdr-tq/internal/i18n"
)

type RunStatus string

const (
	RunRunning   RunStatus = "running"
	RunSucceeded RunStatus = "succeeded"
	RunFailed    RunStatus = "failed"
	RunLost      RunStatus = "lost" // the tab closed without a report
	RunCancelled RunStatus = "cancelled"
)

type RunMode string

const (
	RunTab        RunMode = "tab"
	RunBackground RunMode = "background"
)

// Outcome is how a run ended: what the agent reported (tq report) or why tq finished the run itself.
type Outcome string

const (
	Success  Outcome = "success"
	Fail     Outcome = "fail"
	Changes  Outcome = "changes"
	Pass     Outcome = "pass"
	Degraded Outcome = "degraded"

	OutcomeStartFailed Outcome = "start"   // the agent did not start
	OutcomeMoved       Outcome = "moved"   // the subtask was moved while the agent worked
	OutcomeStopped     Outcome = "stopped" // I closed the agent
)

// Hint explains the outcome in an agent brief.
func (o Outcome) Hint() string {
	switch o {
	case Success:
		return i18n.T("the stage is done")
	case Fail:
		return i18n.T("it did not work out, describe what is in the way")
	case Pass:
		return i18n.T("all is well")
	case Changes:
		return i18n.T("rework needed, list the comments")
	case Degraded:
		return i18n.T("a problem, do not roll anything back")
	}
	return string(o)
}

// OK: the outcome moves the subtask further along the route.
func (o Outcome) OK() bool { return o == Success || o == Pass }

// Outcomes the agent may report at the stage; the first one means "all done".
func (s Stage) Outcomes() []Outcome {
	switch {
	case s.OnChanges != "":
		return []Outcome{Pass, Changes, Fail}
	case s.Observes():
		return []Outcome{Pass, Degraded}
	}
	return []Outcome{Success, Fail}
}

// RequestKind is the kind of a "needs me" request; it is also the board contract (the asks field).
type RequestKind string

const (
	ReqQuestion     RequestKind = "question"      // the agent asked via tq ask
	ReqAgentBlocked RequestKind = "agent_blocked" // the agent is waiting in its tab
	ReqStalled      RequestKind = "stalled"       // the agent exited without a report
	ReqFailure      RequestKind = "failure"
	ReqDegradation  RequestKind = "degradation"
	ReqRounds       RequestKind = "rounds" // review rounds ran out
	ReqResult       RequestKind = "result" // the agent finished, I decide what next
	ReqCIFailed     RequestKind = "ci_failed"
	ReqAutoReview   RequestKind = "auto_review"
	ReqMergeReady   RequestKind = "merge_ready"
	ReqReleaseLate  RequestKind = "release_late"
	ReqCheckMissing RequestKind = "check_missing"
	ReqCheckMe      RequestKind = "check_me"
	ReqDepViolated  RequestKind = "dep_violated"
	ReqTicket       RequestKind = "ticket"
	ReqNoImage      RequestKind = "no_image"
	ReqConflict     RequestKind = "conflict"          // the PR conflicts with its target branch
	ReqChanges      RequestKind = "changes_requested" // a reviewer asked for changes
	ReqReleaseFail  RequestKind = "release_failed"
	ReqNoRepo       RequestKind = "no_repo" // a subtask on a code route has no repository
	ReqSignalFailed RequestKind = "signal_failed"
	ReqPipelineDone RequestKind = "pipeline_done" // every subtask got to the pipeline's stage, no session to tell
	ReqNotClosed    RequestKind = "not_closed"    // a Done subtask the pipeline could not close
	// An adapter notice (adapter kind notices) carries its tone in the kind, as tone follows the kind.
	ReqNoticeBroken RequestKind = "notice_broken"
	ReqNoticeAnswer RequestKind = "notice_answer"
	ReqNoticeOK     RequestKind = "notice_ok"
)

// Tone is how a request to me looks on the board: something broke, an answer is needed, or all is well.
type Tone string

const (
	ToneBroken Tone = "broken"
	ToneAnswer Tone = "answer"
	ToneOK     Tone = "ok"
)

var tones = map[RequestKind]Tone{
	ReqFailure: ToneBroken, ReqDegradation: ToneBroken, ReqCIFailed: ToneBroken, ReqStalled: ToneBroken,
	ReqDepViolated: ToneBroken, ReqNoImage: ToneBroken, ReqReleaseLate: ToneBroken, ReqTicket: ToneBroken,
	ReqConflict: ToneBroken, ReqReleaseFail: ToneBroken, ReqNoticeBroken: ToneBroken, ReqNoRepo: ToneBroken, ReqSignalFailed: ToneBroken,
	ReqResult: ToneOK, ReqMergeReady: ToneOK, ReqPipelineDone: ToneOK, ReqCheckMe: ToneOK, ReqNoticeOK: ToneOK,
}

// Tone of the kind; a kind without one needs an answer.
func (k RequestKind) Tone() Tone {
	if t, ok := tones[k]; ok {
		return t
	}
	return ToneAnswer
}

// NoticeKind is the request kind of an adapter notice with tone t; ok — the tone is known.
func NoticeKind(t Tone) (k RequestKind, ok bool) {
	switch t {
	case ToneBroken:
		return ReqNoticeBroken, true
	case ToneAnswer:
		return ReqNoticeAnswer, true
	case ToneOK:
		return ReqNoticeOK, true
	}
	return "", false
}

// Worse of two tones; "" is no request at all.
func Worse(a, b Tone) Tone {
	rank := map[Tone]int{"": 0, ToneOK: 1, ToneAnswer: 2, ToneBroken: 3}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

// AgentActor is the actor recorded for actions of the agent of run runID.
func AgentActor(runID int64) string { return "agent:" + strconv.FormatInt(runID, 10) }

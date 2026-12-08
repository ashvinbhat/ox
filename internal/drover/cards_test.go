package drover

import (
	"strings"
	"testing"
)

// realCards are the plain reads among the 24 permission cards two chats
// raised on 7 Dec (a review-pr fork and a Slack read), each of which he
// allowed. The home and the Java paths are made up; the shape of each
// command is as it ran.
var realCards = map[string]string{
	"b4dcac/65":  `cd HOME/.ox/worktrees/backend/review-7514 && git log --oneline 4528ac5b6..c3283acc; echo; git merge-base --is-ancestor 4528ac5b6 c3283acc && echo "fast-forward (no rebase)"; git diff --stat 4528ac5b6 c3283acc; wc -l HOME/.ox/reviews/work/CBX1-backend-7514/interdiff.patch; echo; gh pr checks 7514 --repo CBX1/backend 2>&1 | head -20`,
	"b4dcac/70":  `cd HOME/.ox/worktrees/backend/review-7514 && gh run view 47773389496 --repo CBX1/backend --json name,event,conclusion,headSha,jobs --jq '{name,event,conclusion,head:.headSha[0:9],jobs:[.jobs[]|{name,conclusion}]}'; gh run view 47773391630 --repo CBX1/backend --json name,event,status,headSha --jq '{name,event,status,head:.headSha[0:9]}'`,
	"b4dcac/75":  `cd HOME/.ox/worktrees/backend/review-7514 && git diff 4528ac5b6 c3283acc -- application/ core/ svc/src/main`,
	"b4dcac/79":  `cd HOME/.ox/worktrees/backend/review-7514 && git diff 4528ac5b6 c3283acc -- workflow/ dm/src/main/Planner.java cm/src/test/activity cm/src/test/FactsTest.java; git diff 4528ac5b6 c3283acc --stat -- dm/src/main/Writer.java`,
	"b4dcac/83":  `cd HOME/.ox/worktrees/backend/review-7514 && git checkout -q c3283acc 2>&1 | tail -1; git log --oneline -1; echo "-- saveEntity left:"; grep -rn 'saveEntity(' --include='*.java' . | grep -v '/target/' | head; echo "-- typeArgument:"; grep -n 'typeArgument' -A25 application/src/test/arch/ArchTestSupport.java | head -45`,
	"b4dcac/101": `cd HOME/.ox/worktrees/backend/review-7514 && S=application/rules_store/9f3e1c2a; grep -E '\.(StepService|CampaignService|OfferService) calls' $S; echo "--"; sed -n 60,80p application/src/test/arch/RawCallerArchTest.java; ls application/src/test/arch/ | grep -i raw`,
	"b4dcac/91":  `cd HOME/.ox/worktrees/backend/review-7514 && git diff 4528ac5b6 c3283acc -- dm/src/main/Writer.java | grep '^[-+]' | grep -v '^[-+][-+]'; echo "-- leftover old names:"; grep -n 'factsService\|editService' dm/src/main/Writer.java | head; echo "-- F3:"; ls cm/src/test/NameConflictTest.java 2>&1 | tail -1; grep -n 'void enrichConflict' cm/src/test/StoreTest.java`,
	"b4dcac/96":  `cd HOME/.ox/worktrees/backend/review-7514 && S=application/rules_store/9f3e1c2a; echo "-- facade->own-store lines still frozen:"; for pair in "StepService:StepStore" "CampaignService:CampaignStore" "OfferService:OfferStore"; do f=${pair%%:*}; s=${pair##*:}; grep -E "\.$f calls .*\.$s\." $S; done; echo "-- freeze store update setting:"; grep -rn 'allowStoreUpdate\|allowStoreCreation' application/src/test/resources/archunit.properties 2>/dev/null; echo "-- exemption tests:"; grep -n '@Test' -A1 application/src/test/arch/RawCallerArchTest.java | grep void; grep -rln 'Facade' application/src/test/arch/ | head`,
	"b4dcac/105": `cd HOME/.ox/worktrees/backend/review-7514 && gh api repos/CBX1/backend/pulls/7514/comments --jq '.[] | select(.user.login | test("dars") | not) | select(.in_reply_to_id != null or .user.login != "someone") | {id, user:.user.login, reply_to:.in_reply_to_id, path, body:(.body|.[0:300])}'; echo "-- issue comments:"; gh api repos/CBX1/backend/issues/7514/comments --jq '.[] | select(.user.login | test("dars") | not) | {user:.user.login, created_at, body:(.body|.[0:500])}'; echo "-- body mentions:"; gh pr view 7514 --repo CBX1/backend --json body --jq .body | grep -n -i 'renamed\|skill\|saveEntity\|facade may\|Raw' ; git diff 4528ac5b6 c3283acc --stat -- .agents | tail -1`,
	"b4dcac/119": `cd HOME/.ox/worktrees/backend/review-7514 && grep -n 'isFacadeCallingItsOwnStore(JavaClass' application/src/test/arch/RawCallerArchTest.java; git diff 2ae9ed87 c3283acc --stat -- application/src/test/arch/RawCallerArchTest.java | tail -1`,
	"b4dcac/147": `ox journal add --help 2>&1 | head -20`,
	"f38e68/26":  `ls ~/.ox/delight/ 2>&1 | head -20`,
}

func TestClassifyRealCards(t *testing.T) {
	home, p := shellHome(t)
	for name, cmd := range realCards {
		if v := classifyBash(strings.ReplaceAll(cmd, "HOME", home), p); v.Kind != kindRead {
			t.Errorf("%s: got %v (%s), want a read", name, v.Kind, v.Why)
		}
	}
}

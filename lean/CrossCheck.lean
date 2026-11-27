import ViperCli.Protocol
/-! Same cases as Go `TestCrossCheckLean` (crosscheck_test.go). `python3 -I crosscheck.py` compares the two outputs.
Parties: a = ⟨1⟩, b = ⟨2⟩, c = ⟨3⟩. Format per line: `case=ok:<text>` | `case=reject` | `case=<number>`. -/
open ViperCli

def a : Identity := ⟨1⟩
def b : Identity := ⟨2⟩
def c : Identity := ⟨3⟩

def opt : Option String → String
  | some s => s!"ok:{s}"
  | none => "reject"

def recv : Option (Identity × String) → String
  | some (p, s) => s!"ok:{if p == a then "a" else if p == b then "b" else "c"}:{s}"
  | none => "reject"

def shown : Shown → String
  | .plain s => s!"ok:{s}"
  | .raw _ => "raw"

def cases : List (String × String) := [
  ("recipient", opt (decrypt b a (sealFor a b "hi"))),
  ("sender", opt (decrypt a b (sealFor a b "hi"))),
  ("outsider", opt (decrypt c a (sealFor a b "hi"))),
  ("wrong_claimed_sender", opt (decrypt b c (sealFor a b "hi"))),
  ("tampered", opt (decrypt b a (tamper (sealFor a b "hi")))),
  ("receive", recv (receive b (send a b "hi" 5))),
  ("reflection", recv (receive a (reflect (send a b "hi" 5)))),
  ("replay_second", recv (receive b (send a b "hi" 5))),
  ("ts_rewrite", recv (receive b { send a b "hi" 5 with ts := 99 })),
  ("history_foreign", shown (showOne a (send b c "hi" 5))),
  ("history_mine", shown (showOne a (send a b "hi" 5))),
  ("size_hello", toString (wireSize (sealFor a b "hello"))),
  ("size_e_acute", toString (wireSize (sealFor a b "é")))]

#eval IO.println (String.intercalate "\n" (cases.map fun (k, v) => s!"{k}={v}"))

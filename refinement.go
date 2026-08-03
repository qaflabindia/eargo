package ear

import "sync"

// refinement -- the bridge that lets the Optimizer's dev-time work take effect
// on the live, typed Signatures the runtime reasons with.
//
// EAR's Go edition reconceived the DSPy layer as typed Signature[In, Out] value
// vars, not Python's mutable Judgment objects. The Optimizer refines a
// Signature's instruction (and demos) against the runtime's own trail -- but a
// value var cannot be mutated in place and have every caller see it. This small
// registry closes that gap: a Signature declared with a Name registers its base
// Judgment here; Signature.Run consults the registry, so a refinement applied
// through setRefinement reaches the live pipeline. It is the Go analogue of
// Python's signatures.REGISTRY plus save/load_instructions.
//
// Refinements are process-global -- the same scope Python's are (editing the
// shared instruction), and the same scope save/load_instructions persists.
var (
	refinedMu       sync.RWMutex
	refinedRegistry = map[string]*Judgment{}
)

// registerRefinable records a typed signature's base Judgment under name so the
// Optimizer can refine its instruction and demos and have Signature.Run pick the
// refinement up. Called from init for the refineable signatures.
func registerRefinable[In, Out any](name string, s Signature[In, Out]) {
	j := Judgment{
		Instruction:   s.Instruction,
		Inputs:        cachedFields(typeOf[In](), false),
		Outputs:       cachedFields(typeOf[Out](), true),
		CacheBoundary: s.CacheBoundary,
	}
	refinedMu.Lock()
	refinedRegistry[name] = &j
	refinedMu.Unlock()
}

// refinedJudgment returns a consistent snapshot of the registered judgment for
// name, if one is registered. Read under the lock so a concurrent refinement is
// never seen half-applied.
func refinedJudgment(name string) (Judgment, bool) {
	refinedMu.RLock()
	defer refinedMu.RUnlock()
	j, ok := refinedRegistry[name]
	if !ok {
		return Judgment{}, false
	}
	return *j, true
}

// setRefinement updates the registered judgment's instruction and demos under
// the write lock. An empty instruction leaves the current one; demos are
// replaced (nil clears them). Reports whether a judgment was registered under
// name.
func setRefinement(name, instruction string, demos []map[string]any) bool {
	refinedMu.Lock()
	defer refinedMu.Unlock()
	j, ok := refinedRegistry[name]
	if !ok {
		return false
	}
	if instruction != "" {
		j.Instruction = instruction
	}
	j.Demos = demos
	return true
}

// refinableNames lists the registered signature names, sorted, for save/load.
func refinableNames() []string {
	refinedMu.RLock()
	defer refinedMu.RUnlock()
	names := make([]string, 0, len(refinedRegistry))
	for name := range refinedRegistry {
		names = append(names, name)
	}
	sortStrings(names)
	return names
}

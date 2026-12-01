// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/operator/common"
)

const entry = "qwen2.5-0.5b-instruct"

func modelDeployment(ns, name, phase string, ready, minR, maxR int32, conds ...metav1.Condition) *v1alpha1.ModelDeployment {
	return &v1alpha1.ModelDeployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec: v1alpha1.ModelDeploymentSpec{Model: entry, Aliases: []string{"chat-default"},
			Autoscaling: v1alpha1.Autoscaling{MinReplicas: minR, MaxReplicas: maxR, QueueTarget: 4}},
		Status: v1alpha1.ModelDeploymentStatus{Phase: phase, ReadyReplicas: ready, Conditions: conds},
	}
}

// catalogRows is the catalogue table of `jazo model list`: GPU entries show
// their minimum GPU memory, the others a dash; gated entries say so.
func catalogRows() string {
	row := func(a, b, c, d, e, f string) string {
		return fmt.Sprintf("%-32s%-10s%-12s%-11s%-12s%s\n", a, b, c, d, e, f)
	}
	return row("NOM", "RUNTIME", "TÂCHE", "GPU (GIO)", "LICENCE", "ACCÈS RESTREINT") +
		row("bge-m3", "llamacpp", "embeddings", "—", "MIT", "non") +
		row("gemma-2-9b-it", "vllm", "chat", "—", "gemma", "oui") +
		row("gpt-oss-120b", "vllm", "chat", "68", "Apache-2.0", "non") +
		row("gpt-oss-20b", "vllm", "chat", "16", "Apache-2.0", "non") +
		row("llama-3.1-8b-instruct", "vllm", "chat", "—", "llama3.1", "oui") +
		row("mistral-7b-instruct-v0.3-awq", "vllm", "chat", "10", "Apache-2.0", "non") +
		row("mistral-small-3.2-24b-instruct", "vllm", "chat", "55", "Apache-2.0", "non") +
		row(entry, "llamacpp", "chat", "—", "Apache-2.0", "non") +
		row("qwen2.5-7b-instruct-awq", "vllm", "chat", "10", "Apache-2.0", "non") +
		row("qwen3.8-27b", "vllm", "chat", "60", "Apache-2.0", "non")
}

func TestPrintPhase(t *testing.T) {
	var b strings.Builder
	printPhase(&b, "qwen-a", "Running")
	if got, want := b.String(), "Modèle qwen-a prêt (phase Running)\n"; got != want {
		t.Errorf("Running: %q, want %q", got, want)
	}
	b.Reset()
	printPhase(&b, "qwen-a", "Pending")
	if got, want := b.String(), "Modèle qwen-a accepté, en attente (phase Pending)\n"; got != want {
		t.Errorf("Pending: %q, want %q", got, want)
	}
}

func TestModelList(t *testing.T) {
	conflict := metav1.Condition{Type: v1alpha1.ConditionAliasConflict, Status: metav1.ConditionTrue, Reason: v1alpha1.ReasonAliasConflict,
		Message: `"chat-default" is owned by the older ModelDeployment jazo-models/qwen2-5-0-5b; not served by this one`, LastTransitionTime: metav1.Now()}
	h := newHarness(t,
		modelDeployment("tenant-acme", "mine", "Pending", 0, 1, 3, conflict),
		modelDeployment("jazo-models", "qwen2-5-0-5b", "Running", 1, 1, 1),
	)
	dep := func(a, b, c, d, e, f, g, i, j, k string) string {
		return fmt.Sprintf("%-14s%-13s%-23s%-28s%-10s%-5s%-9s%-10s%-14s%s\n", a, b, c, d, e, f, g, i, j, k)
	}
	want := "Catalogue\n" +
		catalogRows() +
		"\nModèles déployés\n" +
		dep("NOM", "ESPACE", "MODÈLE", "NOM SERVI", "RUNTIME", "GPU", "PHASE", "RÉPLICAS", "ALIAS", "CONFLIT") +
		dep("qwen2-5-0-5b", "jazo-models", entry, entry, "llamacpp", "-", "Running", "1/1", "chat-default", "non") +
		dep("mine", "tenant-acme", entry, "acme/"+entry, "llamacpp", "-", "Pending", "0/1-3", "chat-default", "oui") +
		"\nConflits d'alias :\n  tenant-acme/mine : " + conflict.Message + "\n"
	if out := h.ok("model", "list"); out != want {
		t.Errorf("stdout =\n%s\nwant\n%s", out, want)
	}
}

func TestModelList_noneDeployed(t *testing.T) {
	h := newHarness(t)
	out := h.ok("model", "list")
	want := "Catalogue\n" + catalogRows() +
		"\nModèles déployés\nAucun modèle déployé.\n"
	if out != want {
		t.Errorf("stdout =\n%s\nwant\n%s", out, want)
	}
}

func TestModelDeploy_unknownEntryRefusedBeforeAnyCall(t *testing.T) {
	h := newHarness(t)
	out, errOut := h.fails("model", "deploy", "gpt-5", "--tenant", "acme")
	if out != "" || errOut != "Erreur : entrée inconnue du catalogue : gpt-5 ; `jazo model list`\n" {
		t.Errorf("stdout = %q, stderr = %q", out, errOut)
	}
	if h.built != 0 {
		t.Errorf("the cluster client was built %d times, want no API call", h.built)
	}
}

func TestModelDeploy_gatedEntryRefusedBeforeAnyCall(t *testing.T) {
	h := newHarness(t)
	out, errOut := h.fails("model", "deploy", "llama-3.1-8b-instruct", "--tenant", "acme")
	if out != "" || errOut != "Erreur : modèle à accès restreint : non déployable\n" {
		t.Errorf("stdout = %q, stderr = %q", out, errOut)
	}
	if h.built != 0 {
		t.Errorf("the cluster client was built %d times, want no API call", h.built)
	}
}

func TestModelDeploy_sharedByDefault(t *testing.T) {
	h := newHarness(t, tenant("default", "Locataire par défaut", 0, 0))
	out := h.ok("model", "deploy", entry, "--alias", "chat-default")
	want := "ModelDeployment jazo-models/qwen2-5-0-5b-instruct appliqué (nom servi " + entry + ")\n" +
		"Modèle qwen2-5-0-5b-instruct accepté, en attente (phase Downloading)\n" +
		"Modèles autorisés ajoutés au locataire default : chat-default, " + entry + "\n"
	if out != want {
		t.Errorf("stdout =\n%s\nwant\n%s", out, want)
	}
	var md v1alpha1.ModelDeployment
	if err := h.c.C.Get(t.Context(), keyOf("jazo-models", "qwen2-5-0-5b-instruct"), &md); err != nil {
		t.Fatal(err)
	}
	a := md.Spec.Autoscaling
	if md.Spec.Model != entry || !slices.Equal(md.Spec.Aliases, []string{"chat-default"}) || a.MinReplicas != 1 || a.MaxReplicas != 1 || a.QueueTarget != 4 {
		t.Errorf("spec = %+v", md.Spec)
	}
	tn, _ := h.c.GetTenant(t.Context(), "default")
	if !slices.Equal(tn.Spec.AllowedModels, []string{"chat-default", entry}) {
		t.Errorf("allowedModels = %v", tn.Spec.AllowedModels)
	}

	// Deploying again changes nothing in the tenant.
	out = h.ok("model", "deploy", entry, "--shared", "--alias", "chat-default")
	if want := "ModelDeployment jazo-models/qwen2-5-0-5b-instruct appliqué (nom servi " + entry + ")\n" +
		"Modèle qwen2-5-0-5b-instruct accepté, en attente (phase Downloading)\n" +
		"Modèles autorisés du locataire default : déjà à jour\n"; out != want {
		t.Errorf("second deploy: stdout =\n%s\nwant\n%s", out, want)
	}
}

func TestModelDeploy_dedicated(t *testing.T) {
	h := newHarness(t, tenant("acme", "Acme", 0, 0))
	out := h.ok("model", "deploy", entry, "--tenant", "acme", "--name", "mine", "--min", "1", "--max", "3", "--queue-target", "8")
	want := "ModelDeployment tenant-acme/mine appliqué (nom servi acme/" + entry + ")\n" +
		"Modèle mine accepté, en attente (phase Downloading)\n" +
		"Modèles autorisés ajoutés au locataire acme : acme/" + entry + "\n"
	if out != want {
		t.Errorf("stdout =\n%s\nwant\n%s", out, want)
	}
	var md v1alpha1.ModelDeployment
	if err := h.c.C.Get(t.Context(), keyOf("tenant-acme", "mine"), &md); err != nil {
		t.Fatal(err)
	}
	if a := md.Spec.Autoscaling; a.MinReplicas != 1 || a.MaxReplicas != 3 || a.QueueTarget != 8 || len(md.Spec.Aliases) != 0 {
		t.Errorf("spec = %+v", md.Spec)
	}
}

func TestModelDeploy_notReady(t *testing.T) {
	h := newHarness(t, tenant("default", "Locataire par défaut", 0, 0))
	h.operator = false
	_, errOut := h.fails("model", "deploy", entry)
	if errOut != "Erreur : le modèle n'est pas prêt après 50ms : condition Ready absente ; "+operatorLogsHint+"\n" {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestModelDeploy_refusals(t *testing.T) {
	h := newHarness(t)
	if _, errOut := h.fails("model", "deploy", entry, "--tenant", "acme", "--shared"); errOut != "Erreur : --tenant et --shared sont exclusifs\n" {
		t.Errorf("exclusive: stderr = %q", errOut)
	}
	if _, errOut := h.fails("model", "deploy", entry, "--tenant", "nope"); errOut != "Erreur : locataire inconnu : nope\n" {
		t.Errorf("unknown tenant: stderr = %q", errOut)
	}
	if _, errOut := h.fails("model", "deploy", entry, "--min", "2", "--max", "1"); errOut != "Erreur : --max (1) doit être supérieur ou égal à --min (2)\n" {
		t.Errorf("bounds: stderr = %q", errOut)
	}
}

func TestModelDelete(t *testing.T) {
	h := newHarness(t,
		modelDeployment("jazo-models", "qwen2-5-0-5b", "Running", 1, 1, 1),
		modelDeployment("tenant-acme", "mine", "Running", 1, 1, 1))
	if out := h.ok("model", "delete", "mine", "--tenant", "acme"); out != "Modèle mine supprimé (tenant-acme)\n" {
		t.Errorf("stdout = %q", out)
	}
	if out := h.ok("model", "delete", "qwen2-5-0-5b"); out != "Modèle qwen2-5-0-5b supprimé (jazo-models)\n" {
		t.Errorf("stdout = %q", out)
	}
	list, err := h.c.ListModelDeployments(t.Context())
	if err != nil || len(list) != 0 {
		t.Errorf("remaining = %v, %v", list, err)
	}
	if _, errOut := h.fails("model", "delete", "mine", "--tenant", "acme"); errOut != "Erreur : modèle inconnu : tenant-acme/mine\n" {
		t.Errorf("unknown: stderr = %q", errOut)
	}
}

func keyOf(ns, name string) client.ObjectKey { return client.ObjectKey{Namespace: ns, Name: name} }

func TestModelDeploy_clusterAndNameFlags(t *testing.T) {
	h := newHarness(t, tenant("default", "Locataire par défaut", 0, 0))
	h.ok("model", "deploy", entry, "--cluster", "prod", "--name", "x")
	if h.kubeconfig != "/prod/kubeconfig" {
		t.Errorf("kubeconfig = %q, want the one of cluster prod", h.kubeconfig)
	}
	var md v1alpha1.ModelDeployment
	if err := h.c.C.Get(t.Context(), keyOf("jazo-models", "x"), &md); err != nil {
		t.Errorf("--name must name the ModelDeployment: %v", err)
	}
}

func withAliases(md *v1alpha1.ModelDeployment, aliases ...string) *v1alpha1.ModelDeployment {
	md.Spec.Aliases = aliases
	return md
}

func TestModelDeploy_refusesNameDeclaredInAnotherNamespace(t *testing.T) {
	h := newHarness(t, tenant("acme", "Acme", 0, 0), tenant("default", "Défaut", 0, 0),
		modelDeployment("jazo-models", "qwen2-5-0-5b", "Running", 1, 1, 1),
		withAliases(modelDeployment("tenant-acme", "mine", "Running", 1, 1, 1), entry))

	out, errOut := h.fails("model", "deploy", entry, "--tenant", "acme", "--name", "other", "--alias", "chat-default")
	if out != "" || errOut != "Erreur : alias chat-default déjà déclaré par jazo-models/qwen2-5-0-5b\n" {
		t.Errorf("alias: stdout = %q, stderr = %q", out, errOut)
	}
	// A shared deploy serves the model name, declared as an alias by tenant-acme/mine.
	out, errOut = h.fails("model", "deploy", entry, "--name", "shared2")
	if out != "" || errOut != "Erreur : nom servi "+entry+" déjà déclaré par tenant-acme/mine\n" {
		t.Errorf("served name: stdout = %q, stderr = %q", out, errOut)
	}
	for _, k := range []client.ObjectKey{keyOf("tenant-acme", "other"), keyOf("jazo-models", "shared2")} {
		var md v1alpha1.ModelDeployment
		if err := h.c.C.Get(t.Context(), k, &md); err == nil {
			t.Errorf("%s applied despite the refusal", k)
		}
	}
	for _, name := range []string{"acme", "default"} {
		if tn, _ := h.c.GetTenant(t.Context(), name); len(tn.Spec.AllowedModels) != 0 {
			t.Errorf("tenant %s allowedModels = %v, want unchanged", name, tn.Spec.AllowedModels)
		}
	}
}

func TestModelDeploy_conflictingAliasNotAllowed(t *testing.T) {
	h := newHarness(t, tenant("default", "Défaut", 0, 0),
		withAliases(modelDeployment("jazo-models", "older", "Running", 1, 1, 1), "chat-x"))
	msg := common.FormatAliasConflict(map[string]string{"chat-x": "jazo-models/older"})
	h.aliasConflict = msg
	out, errOut, err := h.run("", "model", "deploy", entry, "--name", "newer", "--alias", "chat-x,chat-y")
	if err != nil {
		t.Fatalf("err = %v, stderr = %q", err, errOut)
	}
	want := "ModelDeployment jazo-models/newer appliqué (nom servi " + entry + ")\n" +
		"Modèle newer accepté, en attente (phase Downloading)\n" +
		"Modèles autorisés ajoutés au locataire default : chat-y, " + entry + "\n"
	if out != want {
		t.Errorf("stdout =\n%s\nwant\n%s", out, want)
	}
	if wantErr := "Avertissement : alias chat-x en conflit, non ajouté aux modèles autorisés : " + msg + "\n"; errOut != wantErr {
		t.Errorf("stderr = %q, want %q", errOut, wantErr)
	}
	tn, _ := h.c.GetTenant(t.Context(), "default")
	if !slices.Equal(tn.Spec.AllowedModels, []string{"chat-y", entry}) {
		t.Errorf("allowedModels = %v", tn.Spec.AllowedModels)
	}
}

func TestModelDelete_prunesAllowedModels(t *testing.T) {
	acme := tenant("acme", "Acme", 0, 0)
	acme.Spec.AllowedModels = []string{"acme/" + entry, "both", "chat-a", "keep"}
	def := tenant("default", "Défaut", 0, 0)
	def.Spec.AllowedModels = []string{"chat-default", entry}
	h := newHarness(t, acme, def,
		withAliases(modelDeployment("tenant-acme", "mine", "Running", 1, 1, 1), "chat-a", "both"),
		withAliases(modelDeployment("tenant-acme", "other", "Running", 1, 1, 1), "both"),
		modelDeployment("jazo-models", "qwen2-5-0-5b", "Running", 1, 1, 1))

	out := h.ok("model", "delete", "mine", "--tenant", "acme")
	if want := "Modèle mine supprimé (tenant-acme)\nModèles retirés des modèles autorisés du locataire acme : chat-a\n"; out != want {
		t.Errorf("stdout = %q, want %q", out, want)
	}
	tn, _ := h.c.GetTenant(t.Context(), "acme")
	if !slices.Equal(tn.Spec.AllowedModels, []string{"acme/" + entry, "both", "keep"}) {
		t.Errorf("allowedModels after mine = %v", tn.Spec.AllowedModels)
	}
	h.ok("model", "delete", "other", "--tenant", "acme")
	tn, _ = h.c.GetTenant(t.Context(), "acme")
	if !slices.Equal(tn.Spec.AllowedModels, []string{"keep"}) {
		t.Errorf("allowedModels after other = %v", tn.Spec.AllowedModels)
	}

	// A shared instance belongs to the default tenant. Its names are the
	// last ones: an empty list would revoke every key inheriting it, so the
	// list is kept.
	out, errOut, err := h.run("", "model", "delete", "qwen2-5-0-5b")
	if err != nil || out != "Modèle qwen2-5-0-5b supprimé (jazo-models)\n" {
		t.Errorf("shared: err = %v, stdout = %q", err, out)
	}
	if want := "Avertissement : modèles autorisés du locataire default conservés : chat-default, " + entry + " étaient les derniers\n"; errOut != want {
		t.Errorf("shared: stderr = %q, want %q", errOut, want)
	}
	tn, _ = h.c.GetTenant(t.Context(), "default")
	if !slices.Equal(tn.Spec.AllowedModels, []string{"chat-default", entry}) {
		t.Errorf("default allowedModels = %v, want unchanged", tn.Spec.AllowedModels)
	}
}

// Deleting a shared model must clear it from every tenant that listed it,
// including chat: otherwise the chat UI keeps offering a model that is gone.
func TestModelDelete_prunesChatTenantAllowedModels(t *testing.T) {
	def := tenant("default", "Défaut", 0, 0)
	def.Spec.AllowedModels = []string{"chat-default", entry, "keep"}
	chat := tenant("chat", "Interface de chat", 0, 0)
	chat.Spec.AllowedModels = []string{"chat-default", entry, "keep"}
	h := newHarness(t, def, chat,
		modelDeployment("jazo-models", "qwen2-5-0-5b", "Running", 1, 1, 1))

	out := h.ok("model", "delete", "qwen2-5-0-5b")
	want := "Modèle qwen2-5-0-5b supprimé (jazo-models)\n" +
		"Modèles retirés des modèles autorisés du locataire chat : chat-default, " + entry + "\n" +
		"Modèles retirés des modèles autorisés du locataire default : chat-default, " + entry + "\n"
	if out != want {
		t.Errorf("stdout = %q, want %q", out, want)
	}
	for _, name := range []string{"chat", "default"} {
		tn, _ := h.c.GetTenant(t.Context(), name)
		if !slices.Equal(tn.Spec.AllowedModels, []string{"keep"}) {
			t.Errorf("%s allowedModels = %v, want [keep]", name, tn.Spec.AllowedModels)
		}
	}
}

func TestModelDelete_refusesFluxManagedUnlessForced(t *testing.T) {
	md := modelDeployment("jazo-models", "qwen2-5-0-5b", "Running", 1, 1, 1)
	md.Labels = map[string]string{"kustomize.toolkit.fluxcd.io/name": "models"}
	h := newHarness(t, md)
	out, errOut := h.fails("model", "delete", "qwen2-5-0-5b")
	if out != "" || errOut != "Erreur : modèle géré par la plateforme (Flux) : supprimez-le dans platform-core\n" {
		t.Errorf("stdout = %q, stderr = %q", out, errOut)
	}
	if _, err := h.c.GetModelDeployment(t.Context(), "jazo-models", "qwen2-5-0-5b"); err != nil {
		t.Fatalf("deleted despite the refusal: %v", err)
	}
	if out := h.ok("model", "delete", "qwen2-5-0-5b", "--force"); out != "Modèle qwen2-5-0-5b supprimé (jazo-models)\n" {
		t.Errorf("--force: stdout = %q", out)
	}
}

// --gpu-fraction and --gpu-count set spec.gpu of a vLLM entry.
func TestModelDeploy_gpuShare(t *testing.T) {
	h := newHarness(t, tenant("acme", "Acme", 0, 0))
	h.ok("model", "deploy", "qwen2.5-7b-instruct-awq", "--tenant", "acme", "--name", "half", "--gpu-fraction", "0.5")
	h.ok("model", "deploy", "qwen2.5-7b-instruct-awq", "--tenant", "acme", "--name", "two", "--gpu-count", "2")
	for name, want := range map[string]v1alpha1.GPUSpec{"half": {Fraction: "0.5"}, "two": {Count: 2}} {
		var md v1alpha1.ModelDeployment
		if err := h.c.C.Get(t.Context(), keyOf("tenant-acme", name), &md); err != nil {
			t.Fatal(err)
		}
		if md.Spec.GPU != want || md.Spec.Runtime != "" {
			t.Errorf("%s: spec.gpu %+v, runtime %q; want %+v and the runtime of the catalogue entry", name, md.Spec.GPU, md.Spec.Runtime, want)
		}
	}
}

// The GPU flags are validated before any API call.
func TestModelDeploy_gpuFlagsRefusedBeforeAnyCall(t *testing.T) {
	h := newHarness(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"qwen2.5-7b-instruct-awq", "--gpu-fraction", "0.5", "--gpu-count", "1"}, "--gpu-fraction et --gpu-count sont exclusifs"},
		{[]string{entry, "--gpu-fraction", "0.5"}, "--gpu-fraction et --gpu-count sont réservés aux modèles vLLM ; " + entry + " est servi par llamacpp"},
		{[]string{entry, "--gpu-count", "1"}, "--gpu-fraction et --gpu-count sont réservés aux modèles vLLM ; " + entry + " est servi par llamacpp"},
		{[]string{"qwen2.5-7b-instruct-awq", "--gpu-fraction", "1"}, "--gpu-fraction doit être strictement entre 0 et 1, avec deux décimales au plus (ex. 0.5) : 1"},
		{[]string{"qwen2.5-7b-instruct-awq", "--gpu-fraction", "0.125"}, "--gpu-fraction doit être strictement entre 0 et 1, avec deux décimales au plus (ex. 0.5) : 0.125"},
		{[]string{"qwen2.5-7b-instruct-awq", "--gpu-fraction", "0.0"}, "--gpu-fraction doit être strictement entre 0 et 1, avec deux décimales au plus (ex. 0.5) : 0.0"},
		{[]string{"qwen2.5-7b-instruct-awq", "--gpu-count", "0"}, "--gpu-count doit valoir au moins 1"},
	} {
		out, errOut := h.fails(append([]string{"model", "deploy"}, c.args...)...)
		if out != "" || errOut != "Erreur : "+c.want+"\n" {
			t.Errorf("%v: stdout = %q, stderr = %q, want %q", c.args, out, errOut, c.want)
		}
	}
	if h.built != 0 {
		t.Errorf("the cluster client was built %d times, want no API call", h.built)
	}
}

// The deployed models show their runtime and GPU share.
func TestModelList_runtimeAndGPU(t *testing.T) {
	half := modelDeployment("tenant-acme", "half", "Running", 1, 1, 1)
	half.Spec.Model, half.Spec.Aliases, half.Spec.GPU = "qwen2.5-7b-instruct-awq", nil, v1alpha1.GPUSpec{Fraction: "0.5"}
	whole := modelDeployment("tenant-acme", "whole", "Pending", 0, 1, 1)
	whole.Spec.Model, whole.Spec.Aliases = "qwen2.5-7b-instruct-awq", nil
	h := newHarness(t, half, whole, modelDeployment("jazo-models", "qwen2-5-0-5b", "Running", 1, 1, 1))
	out := h.ok("model", "list")
	dep := func(a, b, c, d, e, f, g, i, j, k string) string {
		return fmt.Sprintf("%-14s%-13s%-25s%-30s%-10s%-5s%-9s%-10s%-14s%s\n", a, b, c, d, e, f, g, i, j, k)
	}
	want := "\nModèles déployés\n" +
		dep("NOM", "ESPACE", "MODÈLE", "NOM SERVI", "RUNTIME", "GPU", "PHASE", "RÉPLICAS", "ALIAS", "CONFLIT") +
		dep("qwen2-5-0-5b", "jazo-models", entry, entry, "llamacpp", "-", "Running", "1/1", "chat-default", "non") +
		dep("half", "tenant-acme", "qwen2.5-7b-instruct-awq", "acme/qwen2.5-7b-instruct-awq", "vllm", "0.5", "Running", "1/1", "-", "non") +
		dep("whole", "tenant-acme", "qwen2.5-7b-instruct-awq", "acme/qwen2.5-7b-instruct-awq", "vllm", "1", "Pending", "0/1", "-", "non")
	if i := strings.Index(out, "\nModèles déployés\n"); i < 0 || out[i:] != want {
		t.Errorf("stdout =\n%s\nwant the deployed models\n%s", out, want)
	}
}

// Without a GPU node, a vLLM model is applied and waits (Ready=False/NoGPUNode):
// the command succeeds at once, says so, and allows the model's names.
func TestModelDeploy_noGPUNodeIsAWaitingState(t *testing.T) {
	h := newHarness(t, tenant("acme", "Acme", 0, 0))
	h.modelReady = &metav1.Condition{Type: v1alpha1.ConditionReady, Status: metav1.ConditionFalse,
		Reason: v1alpha1.ReasonNoGPUNode, Message: "aucun nœud GPU"}
	productTimeouts.ModelReady = time.Minute // returns on the condition, not on the timeout
	start := time.Now()
	out := h.ok("model", "deploy", "qwen2.5-7b-instruct-awq", "--tenant", "acme", "--name", "qwen7", "--alias", "chat-a")
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("deploy took %s: it must not wait for the timeout", d)
	}
	want := "ModelDeployment tenant-acme/qwen7 appliqué (nom servi acme/qwen2.5-7b-instruct-awq)\n" +
		"Modèle qwen7 en attente (phase Pending) : aucun nœud GPU : le modèle démarrera à l'arrivée d'un nœud GPU\n" +
		"Modèles autorisés ajoutés au locataire acme : acme/qwen2.5-7b-instruct-awq, chat-a\n"
	if out != want {
		t.Errorf("stdout =\n%s\nwant\n%s", out, want)
	}
	tn, _ := h.c.GetTenant(t.Context(), "acme")
	if !slices.Equal(tn.Spec.AllowedModels, []string{"acme/qwen2.5-7b-instruct-awq", "chat-a"}) {
		t.Errorf("allowedModels = %v", tn.Spec.AllowedModels)
	}
}

// Any other Ready=False reason is still a failure: no allowed model is added.
func TestModelDeploy_otherNotReadyReasonFails(t *testing.T) {
	h := newHarness(t, tenant("acme", "Acme", 0, 0))
	h.modelReady = &metav1.Condition{Type: v1alpha1.ConditionReady, Status: metav1.ConditionFalse,
		Reason: v1alpha1.ReasonInsufficientGPUMemory, Message: "mémoire GPU insuffisante : 5,0 Gio disponibles, 10 Gio requis"}
	_, errOut := h.fails("model", "deploy", "qwen2.5-7b-instruct-awq", "--tenant", "acme", "--gpu-fraction", "0.25")
	if !strings.Contains(errOut, "le modèle n'est pas prêt") || !strings.Contains(errOut, "mémoire GPU insuffisante") {
		t.Errorf("stderr = %q", errOut)
	}
	tn, _ := h.c.GetTenant(t.Context(), "acme")
	if len(tn.Spec.AllowedModels) != 0 {
		t.Errorf("allowedModels = %v, want unchanged", tn.Spec.AllowedModels)
	}
}

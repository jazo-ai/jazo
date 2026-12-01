// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	platform "jazo.ai/platform"
	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/catalog"
	"jazo.ai/platform/internal/operator/common"
	"jazo.ai/platform/internal/product"
)

// catalogPath is the model catalogue in the embedded platform-core tree.
const catalogPath = "platform-core/models/catalog.yaml"

func newModelCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "model", Short: "Gère le catalogue et les déploiements de modèles"}
	cmd.AddCommand(newModelListCmd(), newModelDeployCmd(), newModelDeleteCmd())
	return cmd
}

// embeddedCatalog loads the catalogue of the embedded platform-core.
func embeddedCatalog() (catalog.Catalog, error) {
	f, err := platform.PlatformCore.Open(catalogPath)
	if err != nil {
		return catalog.Catalog{}, fmt.Errorf("catalogue de modèles : %w", err)
	}
	defer func() { _ = f.Close() }()
	return catalog.Load(f)
}

// modelNamespace resolves --tenant / --shared to the ModelDeployment namespace.
func modelNamespace(tenant string, shared bool) (string, error) {
	if tenant != "" && shared {
		return "", errors.New("--tenant et --shared sont exclusifs")
	}
	if tenant != "" {
		return product.TenantNamespace(tenant), nil
	}
	return product.SharedNamespace, nil
}

func newModelListCmd() *cobra.Command {
	var name string
	cmd := productCmd("list", "Affiche le catalogue et les modèles déployés", positional(), func(cmd *cobra.Command, _ []string) error {
		cat, err := embeddedCatalog()
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		_, _ = fmt.Fprintln(out, "Catalogue")
		t := newTable(out, "NOM", "RUNTIME", "TÂCHE", "GPU (GIO)", "LICENCE", "ACCÈS RESTREINT")
		for _, e := range cat.Entries() {
			runtime := e.Runtime
			if runtime == "" {
				runtime = "(tous)"
			}
			gpu := "—"
			if e.MinGPUMemoryGiB > 0 {
				gpu = strconv.Itoa(e.MinGPUMemoryGiB)
			}
			t.row(e.Name, runtime, taskLabel(e.Task), gpu, orDash(e.License), yesNo(e.Gated))
		}
		t.flush()

		// The catalogue is printed even when the cluster cannot be read.
		c, err := productClient(name)
		if err != nil {
			return err
		}
		mds, err := c.ListModelDeployments(cmd.Context())
		if err != nil {
			return fmt.Errorf("lecture des modèles déployés : %w", err)
		}
		_, _ = fmt.Fprintln(out, "\nModèles déployés")
		if len(mds) == 0 {
			_, _ = fmt.Fprintln(out, "Aucun modèle déployé.")
			return nil
		}
		t = newTable(out, "NOM", "ESPACE", "MODÈLE", "NOM SERVI", "RUNTIME", "GPU", "PHASE", "RÉPLICAS", "ALIAS", "CONFLIT")
		var conflicts []string
		for i := range mds {
			md := &mds[i]
			msg, conflict := aliasConflict(md)
			if conflict {
				conflicts = append(conflicts, fmt.Sprintf("  %s/%s : %s", md.Namespace, md.Name, msg))
			}
			rt := deployedRuntime(md, cat)
			t.row(md.Name, md.Namespace, md.Spec.Model, product.ServedName(md), orDash(rt), gpuText(md, rt), orDash(md.Status.Phase),
				replicasText(md), orDash(strings.Join(md.Spec.Aliases, ",")), yesNo(conflict))
		}
		t.flush()
		if len(conflicts) > 0 {
			_, _ = fmt.Fprintf(out, "\nConflits d'alias :\n%s\n", strings.Join(conflicts, "\n"))
		}
		return nil
	})
	addClusterFlag(cmd, &name)
	return cmd
}

func newModelDeployCmd() *cobra.Command {
	var name, tenant, mdName string
	var shared bool
	var aliases []string
	var minR, maxR, queue, gpuCount int32
	var gpuFraction string
	cmd := productCmd("deploy <entrée>", "Déploie un modèle du catalogue, partagé ou dédié à un locataire", positional("entrée"),
		func(cmd *cobra.Command, args []string) error {
			entry := args[0]
			cat, err := embeddedCatalog()
			if err != nil {
				return err
			}
			ce, ok := cat.Get(entry)
			if !ok {
				return fmt.Errorf("entrée inconnue du catalogue : %s ; `jazo model list`", entry)
			}
			if ce.Gated {
				return errors.New("modèle à accès restreint : non déployable")
			}
			gpu, err := gpuShare(cmd, ce, gpuFraction, gpuCount)
			if err != nil {
				return err
			}
			ns, err := modelNamespace(tenant, shared)
			if err != nil {
				return err
			}
			if mdName == "" {
				mdName = product.DefaultDeploymentName(entry)
			}
			if err := checkName("de modèle", mdName, mdName); err != nil {
				return err
			}
			if minR < 1 || queue < 1 {
				return errors.New("--min et --queue-target doivent valoir au moins 1")
			}
			if maxR < minR {
				return fmt.Errorf("--max (%d) doit être supérieur ou égal à --min (%d)", maxR, minR)
			}
			owner := tenant
			if owner == "" {
				owner = product.DefaultTenant
			}
			c, err := productClient(name)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if _, err := c.GetTenant(ctx, owner); apierrors.IsNotFound(err) {
				return fmt.Errorf("locataire inconnu : %s", owner)
			} else if err != nil {
				return err
			}
			md, err := product.BuildModelDeployment(product.DeployRequest{
				Name: mdName, Model: entry, Tenant: tenant, Shared: shared,
				GPUFraction: gpu.Fraction, GPUCount: gpu.Count,
				MinReplicas: minR, MaxReplicas: maxR, QueueTarget: queue, Aliases: aliases,
			}, cat)
			if err != nil {
				return err
			}
			if err := product.CheckNamesFree(ctx, c, md); err != nil {
				return err
			}
			if err := c.ApplyModelDeployment(ctx, md); err != nil {
				return fmt.Errorf("application du ModelDeployment %s/%s : %w", ns, mdName, err)
			}
			out := cmd.OutOrStdout()
			served := product.ServedName(md)
			_, _ = fmt.Fprintf(out, "ModelDeployment %s/%s appliqué (nom servi %s)\n", ns, mdName, served)
			got, err := c.WaitModelDeployment(ctx, ns, mdName, productTimeouts.ModelReady, readyOrWaitingForGPU)
			if err != nil {
				var conds []metav1.Condition
				if got != nil {
					conds = got.Status.Conditions
				}
				return waitError(err, "le modèle n'est pas prêt", productTimeouts.ModelReady, conds)
			}
			if waitingForGPU(got) {
				_, _ = fmt.Fprintf(out, "Modèle %s en attente (phase %s) : aucun nœud GPU : le modèle démarrera à l'arrivée d'un nœud GPU\n",
					mdName, orDash(got.Status.Phase))
			} else {
				printPhase(out, mdName, got.Status.Phase)
			}
			// A name owned by an older ModelDeployment is not served by this
			// one: allowing it would open the other instance to the tenant.
			var allowed []string
			msg, conflict := aliasConflict(got)
			var contested []string
			if conflict {
				contested = common.ParseAliasConflict(msg)
			}
			for _, n := range product.DeclaredNames(md) {
				if slices.Contains(contested, n) {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Avertissement : alias %s en conflit, non ajouté aux modèles autorisés : %s\n", n, msg)
					continue
				}
				allowed = append(allowed, n)
			}
			added, err := c.AddAllowedModels(ctx, owner, allowed...)
			if err != nil {
				return fmt.Errorf("mise à jour des modèles autorisés du locataire %s : %w ; relancez la commande", owner, err)
			}
			if len(added) == 0 {
				_, _ = fmt.Fprintf(out, "Modèles autorisés du locataire %s : déjà à jour\n", owner)
			} else {
				_, _ = fmt.Fprintf(out, "Modèles autorisés ajoutés au locataire %s : %s\n", owner, strings.Join(added, ", "))
			}
			return nil
		})
	addClusterFlag(cmd, &name)
	f := cmd.Flags()
	f.StringVar(&tenant, "tenant", "", "locataire de l'instance dédiée (espace tenant-<locataire>)")
	f.BoolVar(&shared, "shared", false, "instance partagée dans jazo-models (défaut sans --tenant)")
	f.StringVar(&mdName, "name", "", "nom du ModelDeployment (défaut : l'entrée, points remplacés par des tirets)")
	f.StringSliceVar(&aliases, "alias", nil, "alias publics du modèle, séparés par des virgules")
	f.Int32Var(&minR, "min", 1, "nombre minimal de réplicas")
	f.Int32Var(&maxR, "max", 1, "nombre maximal de réplicas")
	f.Int32Var(&queue, "queue-target", 4, "cible d'autoscaling par réplica : requêtes en attente (llama.cpp) ou en cours, en exécution et en attente (vLLM)")
	f.StringVar(&gpuFraction, "gpu-fraction", "", "fraction de GPU par réplica, entre 0 et 1 (ex. 0.5 ; modèles vLLM, exige KAI)")
	f.Int32Var(&gpuCount, "gpu-count", 0, "nombre de GPU entiers par réplica (modèles vLLM ; défaut 1)")
	return cmd
}

// gpuShare validates --gpu-fraction and --gpu-count, before any API call:
// exclusive, for a vLLM entry only, a fraction strictly between 0 and 1.
func gpuShare(cmd *cobra.Command, ce catalog.Entry, fraction string, count int32) (v1alpha1.GPUSpec, error) {
	fractionSet, countSet := cmd.Flags().Changed("gpu-fraction"), cmd.Flags().Changed("gpu-count")
	switch {
	case !fractionSet && !countSet:
		return v1alpha1.GPUSpec{}, nil
	case fractionSet && countSet:
		return v1alpha1.GPUSpec{}, errors.New("--gpu-fraction et --gpu-count sont exclusifs")
	case ce.Runtime != catalog.RuntimeVLLM:
		return v1alpha1.GPUSpec{}, fmt.Errorf("--gpu-fraction et --gpu-count sont réservés aux modèles vLLM ; %s est servi par %s", ce.Name, orDash(ce.Runtime))
	case fractionSet:
		if !product.ValidGPUFraction(fraction) {
			return v1alpha1.GPUSpec{}, fmt.Errorf("--gpu-fraction doit être strictement entre 0 et 1, avec deux décimales au plus (ex. 0.5) : %s", fraction)
		}
		return v1alpha1.GPUSpec{Fraction: fraction}, nil
	case count < 1:
		return v1alpha1.GPUSpec{}, errors.New("--gpu-count doit valoir au moins 1")
	}
	return v1alpha1.GPUSpec{Count: count}, nil
}

// deployedRuntime is the runtime column of a deployed model: spec.runtime,
// else the runtime of its catalogue entry; empty when neither says (the
// operator default applies).
func deployedRuntime(md *v1alpha1.ModelDeployment, cat catalog.Catalog) string {
	if md.Spec.Runtime != "" {
		return string(md.Spec.Runtime)
	}
	if e, ok := cat.Get(md.Spec.Model); ok {
		return e.Runtime
	}
	return ""
}

// gpuText is the GPU column of a deployed model: its fraction or GPU count
// (one by default) for vLLM, a dash otherwise.
func gpuText(md *v1alpha1.ModelDeployment, runtime string) string {
	switch {
	case runtime != string(v1alpha1.RuntimeVLLM):
		return "-"
	case md.Spec.GPU.Fraction != "":
		return md.Spec.GPU.Fraction
	case md.Spec.GPU.Count > 0:
		return strconv.Itoa(int(md.Spec.GPU.Count))
	}
	return "1"
}

// waitingForGPU reports whether md is applied and waits for a GPU node
// (Ready=False/NoGPUNode): its pods start by themselves when one joins.
func waitingForGPU(md *v1alpha1.ModelDeployment) bool {
	c := meta.FindStatusCondition(md.Status.Conditions, v1alpha1.ConditionReady)
	return c != nil && c.Status == metav1.ConditionFalse && c.Reason == v1alpha1.ReasonNoGPUNode
}

// readyOrWaitingForGPU ends the wait of `jazo model deploy`: the model is
// Ready, or only waits for a GPU node. Any other Ready=False keeps waiting.
func readyOrWaitingForGPU(md *v1alpha1.ModelDeployment) bool {
	return meta.IsStatusConditionTrue(md.Status.Conditions, v1alpha1.ConditionReady) || waitingForGPU(md)
}

// reportPrune prints the outcome of pruning allowedModels on a tenant.
func reportPrune(out, errOut io.Writer, r product.PruneResult) {
	if len(r.Kept) > 0 {
		_, _ = fmt.Fprintf(errOut, "Avertissement : modèles autorisés du locataire %s conservés : %s étaient les derniers\n", r.Owner, strings.Join(r.Kept, ", "))
	}
	if len(r.Removed) > 0 {
		_, _ = fmt.Fprintf(out, "Modèles retirés des modèles autorisés du locataire %s : %s\n", r.Owner, strings.Join(r.Removed, ", "))
	}
}

// pruneDeletedModel removes the names of the deleted md from every tenant that
// allows them, not only the owner. Shared models are listed on both default
// and chat; pruning only the owner left chat showing a model that no longer
// exists. Names another ModelDeployment of the same tenant still declares are
// kept, and a tenant's list is never emptied.
func pruneDeletedModel(ctx context.Context, c *product.Client, out, errOut io.Writer, md *v1alpha1.ModelDeployment) error {
	mds, err := c.ListModelDeployments(ctx)
	if err != nil {
		return fmt.Errorf("lecture des modèles déployés : %w", err)
	}
	tenants, err := c.ListTenants(ctx)
	if err != nil {
		return fmt.Errorf("lecture des locataires : %w", err)
	}
	declared := product.DeclaredNames(md)
	for _, tn := range tenants {
		var names []string
		for _, n := range declared {
			still := false
			for i := range mds {
				other := &mds[i]
				if product.OwnerTenant(other.Namespace) == tn.Name && slices.Contains(product.DeclaredNames(other), n) {
					still = true
					break
				}
			}
			if !still {
				names = append(names, n)
			}
		}
		if len(names) == 0 {
			continue
		}
		removed, err := c.RemoveAllowedModels(ctx, tn.Name, names...)
		switch {
		case apierrors.IsNotFound(err):
			continue
		case errors.Is(err, product.ErrLastAllowedModels):
			slices.Sort(names)
			reportPrune(out, errOut, product.PruneResult{Owner: tn.Name, Kept: names})
		case err != nil:
			return fmt.Errorf("mise à jour des modèles autorisés du locataire %s : %w", tn.Name, err)
		default:
			reportPrune(out, errOut, product.PruneResult{Owner: tn.Name, Removed: removed})
		}
	}
	return nil
}

// printPhase reports the outcome of the wait: "prêt" only for a Running model;
// otherwise the ModelDeployment is accepted and still starting or waiting.
func printPhase(out io.Writer, name, phase string) {
	if phase == "Running" {
		_, _ = fmt.Fprintf(out, "Modèle %s prêt (phase %s)\n", name, phase)
		return
	}
	_, _ = fmt.Fprintf(out, "Modèle %s accepté, en attente (phase %s)\n", name, orDash(phase))
}

func newModelDeleteCmd() *cobra.Command {
	var name, tenant string
	var shared, force bool
	cmd := productCmd("delete <nom>", "Supprime un modèle déployé", positional("nom"), func(cmd *cobra.Command, args []string) error {
		mdName := args[0]
		ns, err := modelNamespace(tenant, shared)
		if err != nil {
			return err
		}
		c, err := productClient(name)
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		md, err := c.GetModelDeployment(ctx, ns, mdName)
		if apierrors.IsNotFound(err) {
			return fmt.Errorf("modèle inconnu : %s/%s", ns, mdName)
		} else if err != nil {
			return fmt.Errorf("lecture du modèle %s/%s : %w", ns, mdName, err)
		}
		if _, managed := md.Labels[product.FluxKustomizationLabel]; managed && !force {
			return errors.New("modèle géré par la plateforme (Flux) : supprimez-le dans platform-core")
		}
		if err := c.DeleteModelDeployment(ctx, ns, mdName); apierrors.IsNotFound(err) {
			return fmt.Errorf("modèle inconnu : %s/%s", ns, mdName)
		} else if err != nil {
			return fmt.Errorf("suppression du modèle %s/%s : %w", ns, mdName, err)
		}
		obj := &v1alpha1.ModelDeployment{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: mdName}}
		if err := c.WaitGone(ctx, obj, productTimeouts.ModelGone); err != nil {
			return goneError(err, "le modèle "+ns+"/"+mdName, productTimeouts.ModelGone, "jazo.ai/modeldeployment")
		}
		out := cmd.OutOrStdout()
		_, _ = fmt.Fprintf(out, "Modèle %s supprimé (%s)\n", mdName, ns)
		return pruneDeletedModel(ctx, c, out, cmd.ErrOrStderr(), md)
	})
	addClusterFlag(cmd, &name)
	cmd.Flags().StringVar(&tenant, "tenant", "", "locataire de l'instance dédiée")
	cmd.Flags().BoolVar(&shared, "shared", false, "instance partagée dans jazo-models (défaut sans --tenant)")
	cmd.Flags().BoolVar(&force, "force", false, "supprime aussi un modèle géré par la plateforme (Flux le recrée à la prochaine réconciliation)")
	return cmd
}

// taskLabel is the TÂCHE column of a catalogue entry.
func taskLabel(task string) string {
	if task == catalog.TaskEmbed {
		return "embeddings"
	}
	return task
}

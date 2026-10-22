package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/leo/leo-cli/internal/config"
	"github.com/leo/leo-cli/internal/dockercopy"
	"github.com/spf13/cobra"
)

var dockerInspectPlatform string

type dockerInspectResult struct {
	Name         string            `json:"Name"`
	Digest       string            `json:"Digest"`
	Created      string            `json:"Created"`
	Architecture string            `json:"Architecture"`
	OS           string            `json:"Os"`
	Layers       []string          `json:"Layers"`
	LayersData   []dockerLayerData `json:"LayersData"`
	Config       dockerImageConfig `json:"Config"`
}

type dockerLayerData struct {
	Size int64 `json:"Size"`
}

type dockerImageConfig struct {
	Entrypoint   []string          `json:"Entrypoint"`
	Cmd          []string          `json:"Cmd"`
	WorkingDir   string            `json:"WorkingDir"`
	ExposedPorts map[string]any    `json:"ExposedPorts"`
	Labels       map[string]string `json:"Labels"`
}

var dockerInspectCmd = &cobra.Command{
	Use:   "inspect IMAGE",
	Short: "Show Docker image information",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := loadConfig()
		if err != nil {
			return err
		}
		return runDockerInspect(commandContext(cmd), cfg, args[0], dockerInspectPlatform, cmd.OutOrStdout(), cmd.ErrOrStderr(), execCommand)
	},
}

func init() {
	dockerInspectCmd.Flags().StringVar(&dockerInspectPlatform, "platform", defaultDockerCopyPlatform, "Platform to inspect (OS/ARCH or OS/ARCH/VARIANT)")
	dockerCmd.AddCommand(dockerInspectCmd)
}

func runDockerInspect(ctx context.Context, cfg config.Config, image, platform string, stdout, stderr io.Writer, runner commandRunner) error {
	resolved, err := dockercopy.ResolveSource(cfg.Docker.Registries, image)
	if err != nil {
		return err
	}
	parsed, err := parseCopyPlatform(platform)
	if err != nil {
		return err
	}
	args := []string{"inspect", "--override-os", parsed.os, "--override-arch", parsed.arch}
	if parsed.variant != "" {
		args = append(args, "--override-variant", parsed.variant)
	}
	args = append(args, "docker://"+resolved)

	var output bytes.Buffer
	if err := runner(ctx, "skopeo", args, &output, stderr); err != nil {
		return err
	}
	var info dockerInspectResult
	if err := json.Unmarshal(output.Bytes(), &info); err != nil {
		return fmt.Errorf("parse skopeo inspect output: %w", err)
	}
	// The regular inspect response contains manifest metadata and layer sizes;
	// the image config is exposed by skopeo through a separate --config query.
	configArgs := []string{"inspect", "--config"}
	configArgs = append(configArgs, args[1:]...)
	var configOutput bytes.Buffer
	if err := runner(ctx, "skopeo", configArgs, &configOutput, stderr); err != nil {
		return err
	}
	var configInfo dockerInspectResult
	if err := json.Unmarshal(configOutput.Bytes(), &configInfo); err != nil {
		return fmt.Errorf("parse skopeo inspect config output: %w", err)
	}
	info.Config = configInfo.Config
	return writeDockerInspectTable(stdout, info)
}

func writeDockerInspectTable(out io.Writer, info dockerInspectResult) error {
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	write := func(field, value string) error {
		_, err := fmt.Fprintf(tw, "%s\t%s\n", field, value)
		return err
	}
	if err := write("Name", info.Name); err != nil {
		return err
	}
	if err := write("Digest", info.Digest); err != nil {
		return err
	}
	if err := write("Created", info.Created); err != nil {
		return err
	}
	if err := write("Platform", info.OS+"/"+info.Architecture); err != nil {
		return err
	}
	if err := write("Layers", strconv.Itoa(len(info.Layers))); err != nil {
		return err
	}
	var total int64
	for _, layer := range info.LayersData {
		total += layer.Size
	}
	if total > 0 {
		if err := write("Size", fmt.Sprintf("%s (%d bytes)", formatDockerSize(total), total)); err != nil {
			return err
		}
	}
	if ports := joinMapKeys(info.Config.ExposedPorts); ports != "" {
		if err := write("Exposed ports", ports); err != nil {
			return err
		}
	}
	if info.Config.WorkingDir != "" {
		if err := write("Working directory", info.Config.WorkingDir); err != nil {
			return err
		}
	}
	if entrypoint := strings.Join(info.Config.Entrypoint, " "); entrypoint != "" {
		if err := write("Entrypoint", entrypoint); err != nil {
			return err
		}
	}
	if command := strings.Join(info.Config.Cmd, " "); command != "" {
		if err := write("Command", command); err != nil {
			return err
		}
	}
	labelKeys := make([]string, 0, len(info.Config.Labels))
	for key := range info.Config.Labels {
		labelKeys = append(labelKeys, key)
	}
	sort.Strings(labelKeys)
	for _, key := range labelKeys {
		value := info.Config.Labels[key]
		if err := write("Label "+key, value); err != nil {
			return err
		}
	}
	return tw.Flush()
}

func joinMapKeys(values map[string]any) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}

func formatDockerSize(bytes int64) string {
	const unit = 1024.0
	if bytes < 1024 {
		return fmt.Sprintf("%d B", bytes)
	}
	value := float64(bytes)
	units := []string{"KiB", "MiB", "GiB", "TiB"}
	for _, suffix := range units {
		value /= unit
		if value < unit || suffix == "TiB" {
			return fmt.Sprintf("%.2f %s", value, suffix)
		}
	}
	return fmt.Sprintf("%d B", bytes)
}

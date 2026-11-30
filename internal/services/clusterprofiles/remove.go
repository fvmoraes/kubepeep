package clusterprofiles

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

var ErrRemovalUnavailable = errors.New("kubeconfig removal is unavailable")

type ProfileRemover interface {
	RemoveProfile(context.Context, int64, string) error
}

type FileRemover interface {
	RemoveProfileFile(context.Context, int64, int, string) error
}

func (s *Service) Remove(ctx context.Context, id int64, expectedGeneration string) error {
	if s.Remover == nil {
		return ErrRemovalUnavailable
	}
	return s.Remover.RemoveProfile(ctx, id, expectedGeneration)
}

func (s *Service) RemoveFile(ctx context.Context, id int64, position int, expectedGeneration string) error {
	remover, ok := s.Remover.(FileRemover)
	if !ok {
		return ErrRemovalUnavailable
	}
	return remover.RemoveProfileFile(ctx, id, position, expectedGeneration)
}

// Remove hides a source while preserving its profile ID and associated local
// settings for deliberate re-import. It never opens the referenced files.
func (r *Repository) Remove(ctx context.Context, id int64) error {
	return r.removePaths(ctx, id, nil)
}

func (r *Repository) RemoveFile(ctx context.Context, id int64, position int) error {
	return r.removePaths(ctx, id, &position)
}

// RemovalPaths resolves a UI file position to its server-owned path. Positions
// never change when another file in the same profile is dismissed.
func (r *Repository) RemovalPaths(ctx context.Context, id int64, position *int) ([]string, error) {
	profile, err := r.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if position == nil {
		return profile.Paths, nil
	}
	index := slices.Index(profile.positions, *position)
	if index < 0 {
		return nil, ErrNotFound
	}
	return []string{profile.Paths[index]}, nil
}

func (r *Repository) DismissedPaths(ctx context.Context) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT path FROM dismissed_kubeconfig_files ORDER BY path`)
	if err != nil {
		return nil, fmt.Errorf("cluster profiles: list dismissed paths: %w", err)
	}
	defer rows.Close()
	var paths []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, fmt.Errorf("cluster profiles: scan dismissed path: %w", err)
		}
		paths = append(paths, path)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("cluster profiles: iterate dismissed paths: %w", err)
	}
	return paths, nil
}

func (r *Repository) removePaths(ctx context.Context, id int64, position *int) error {
	r.reconcileMu.Lock()
	defer r.reconcileMu.Unlock()
	paths, err := r.RemovalPaths(ctx, id, position)
	if err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("cluster profiles: begin removal: %w", err)
	}
	defer tx.Rollback()

	now := r.now().UTC().UnixMilli()
	for _, path := range paths {
		if _, err := tx.ExecContext(ctx, `INSERT INTO dismissed_kubeconfig_files(path, removed_at) VALUES (?, ?)`, path, now); err != nil {
			return fmt.Errorf("cluster profiles: dismiss path: %w", err)
		}
	}
	if position == nil {
		if _, err := tx.ExecContext(ctx, `UPDATE cluster_profiles SET removed_at = ?, is_default = 0, updated_at = ? WHERE id = ?`, now, now, id); err != nil {
			return fmt.Errorf("cluster profiles: remove profile: %w", err)
		}
	}
	// A profile whose file set changed may no longer define its remembered
	// context. Clear this shortcut only on profiles that remain usable.
	for _, path := range paths {
		if _, err := tx.ExecContext(ctx, `
			UPDATE cluster_profiles SET context_name = NULL, updated_at = ?
			WHERE removed_at IS NULL AND `+hasVisibleKubeconfig+`
			AND id IN (SELECT cluster_profile_id FROM cluster_profile_kubeconfig_files WHERE path = ?)
		`, now, path); err != nil {
			return fmt.Errorf("cluster profiles: reset changed profile context: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE cluster_profiles SET is_default = 0, updated_at = ? WHERE is_default = 1 AND NOT `+hasVisibleKubeconfig, now); err != nil {
		return fmt.Errorf("cluster profiles: clear hidden default: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE cluster_profiles SET is_default = 1, updated_at = ?
		WHERE NOT EXISTS (SELECT 1 FROM cluster_profiles WHERE is_default = 1)
		AND id = (SELECT id FROM cluster_profiles WHERE removed_at IS NULL AND `+hasVisibleKubeconfig+` ORDER BY name, id LIMIT 1)
	`, now); err != nil {
		return fmt.Errorf("cluster profiles: promote replacement default: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("cluster profiles: commit removal: %w", err)
	}
	return nil
}

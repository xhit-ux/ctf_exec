package repository

import (
	"context"
	"database/sql"

	"github.com/google/uuid"
)

// preserveProblemVersion 由持有逻辑题行锁的发布或投放事务调用。
func preserveProblemVersion(ctx context.Context, tx *sql.Tx, problemID string) (string, error) {
	// 固定前置关系期间，不能同时删除作为前置题的逻辑题。
	prerequisites, err := tx.QueryContext(ctx, `SELECT required.id FROM problem_prerequisites prerequisite
		JOIN problems required ON required.id=prerequisite.prerequisite_id WHERE prerequisite.problem_id=?
		ORDER BY required.id FOR SHARE OF required`, problemID)
	if err != nil {
		return "", err
	}
	defer func() { _ = prerequisites.Close() }()
	for prerequisites.Next() {
	}
	if err := prerequisites.Err(); err != nil {
		return "", err
	}
	versionID := uuid.NewString()
	_, err = tx.ExecContext(ctx, `INSERT INTO problem_versions (
		id, problem_id, revision, title_at_publication, platform_score_at_publication,
		problem_status_at_publication, content_state, content_snapshot
	)
	SELECT ?, p.id, 1 + (SELECT COALESCE(MAX(v.revision), 0) FROM problem_versions v WHERE v.problem_id=p.id),
		p.title, p.platform_score, p.status, 'preserved', JSON_OBJECT(
			'title', p.title, 'description', p.description, 'author', p.author, 'category', p.category,
			'difficulty', p.difficulty, 'type', p.type, 'deploy_mode', p.deploy_mode, 'use_kata', p.use_kata,
			'tags', COALESCE((SELECT JSON_ARRAYAGG(tag) FROM problem_tags WHERE problem_id=p.id), JSON_ARRAY()),
			'prerequisites', COALESCE((SELECT JSON_ARRAYAGG(prerequisite_id) FROM problem_prerequisites WHERE problem_id=p.id), JSON_ARRAY()),
			'flag', (SELECT JSON_OBJECT('type', flag_type, 'rule', flag_rule, 'hash', flag_hash, 'pattern', flag_pattern,
				'example', flag_example, 'inject', flag_inject, 'env_key', flag_env_key, 'sidecar_pattern', flag_sidecar_pattern)
				FROM problem_flags WHERE problem_id=p.id),
			'container', (SELECT JSON_OBJECT('image_name', image_name, 'image_tag', image_tag, 'challenge_port', challenge_port,
				'sidecar_image', sidecar_image, 'sidecar_port', sidecar_port, 'cpu_limit', cpu_limit, 'memory_limit', memory_limit,
				'env', env, 'ttl_seconds', ttl_seconds, 'ingress_host_tpl', ingress_host_tpl)
				FROM problem_containers WHERE problem_id=p.id),
			'hints', COALESCE((SELECT JSON_ARRAYAGG(JSON_OBJECT('id', id, 'content', content, 'cost', cost,
				'sort_order', sort_order, 'is_visible', is_visible)) FROM problem_hints WHERE problem_id=p.id), JSON_ARRAY()),
			'attachments', COALESCE((SELECT JSON_ARRAYAGG(JSON_OBJECT('id', id, 'file_name', file_name,
				'bucket_name', bucket_name, 'object_key', object_key, 'file_size', file_size, 'sha256', sha256))
				FROM attachments WHERE problem_id=p.id), JSON_ARRAY())
		)
	FROM problems p WHERE p.id=?`, versionID, problemID)
	return versionID, err
}

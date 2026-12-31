package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
)

const planSelectCols = `id, name, description, traffic_limit_gb, traffic_rate_x10, valid_days, device_limit, reset_cycle, node_ids_json, inbound_bindings_json, created_at, updated_at`

func resolvePlanTrafficRateX10(rate float64) (int, error) {
	if rate == 0 {
		return model.DefaultTrafficRateX10, nil
	}
	return model.ParseTrafficRateX10(rate)
}

func (s *Store) CreatePlan(ctx context.Context, p model.Plan) (model.Plan, error) {
	now := time.Now().UTC()
	p.Name = strings.TrimSpace(p.Name)
	if p.ResetCycle == "" {
		p.ResetCycle = model.ResetCycleMonthly
	}
	rateX10, err := resolvePlanTrafficRateX10(p.TrafficRate)
	if err != nil {
		return model.Plan{}, err
	}
	p.TrafficRate = model.TrafficRateFromX10(rateX10)
	if p.NodeIDs == nil {
		p.NodeIDs = []int{}
	}
	nodeIDsJSON, err := json.Marshal(p.NodeIDs)
	if err != nil {
		return model.Plan{}, err
	}
	if p.InboundBindings == nil {
		p.InboundBindings = []model.PlanInboundBinding{}
	}
	bindJSON, err := json.Marshal(p.InboundBindings)
	if err != nil {
		return model.Plan{}, err
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO plans(name, description, traffic_limit_gb, traffic_rate_x10, valid_days, device_limit, reset_cycle, node_ids_json, inbound_bindings_json, created_at, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, p.Name, p.Description, p.TrafficLimitGB, rateX10, p.ValidDays, p.DeviceLimit, p.ResetCycle, string(nodeIDsJSON), string(bindJSON), formatTime(now), formatTime(now))
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return model.Plan{}, ErrConflict
		}
		return model.Plan{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return model.Plan{}, err
	}
	p.ID = id
	p.CreatedAt = now
	p.UpdatedAt = now
	return p, nil
}

func (s *Store) UpdatePlan(ctx context.Context, p model.Plan) (model.Plan, error) {
	now := time.Now().UTC()
	p.Name = strings.TrimSpace(p.Name)
	if p.ResetCycle == "" {
		p.ResetCycle = model.ResetCycleMonthly
	}
	rateX10, err := resolvePlanTrafficRateX10(p.TrafficRate)
	if err != nil {
		return model.Plan{}, err
	}
	p.TrafficRate = model.TrafficRateFromX10(rateX10)
	if p.NodeIDs == nil {
		p.NodeIDs = []int{}
	}
	nodeIDsJSON, err := json.Marshal(p.NodeIDs)
	if err != nil {
		return model.Plan{}, err
	}
	if p.InboundBindings == nil {
		p.InboundBindings = []model.PlanInboundBinding{}
	}
	bindJSON, err := json.Marshal(p.InboundBindings)
	if err != nil {
		return model.Plan{}, err
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE plans
		SET name = ?, description = ?, traffic_limit_gb = ?, traffic_rate_x10 = ?, valid_days = ?, device_limit = ?, reset_cycle = ?, node_ids_json = ?, inbound_bindings_json = ?, updated_at = ?
		WHERE id = ?
	`, p.Name, p.Description, p.TrafficLimitGB, rateX10, p.ValidDays, p.DeviceLimit, p.ResetCycle, string(nodeIDsJSON), string(bindJSON), formatTime(now), p.ID)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return model.Plan{}, ErrConflict
		}
		return model.Plan{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return model.Plan{}, ErrNotFound
	}
	return s.GetPlan(ctx, p.ID)
}

func (s *Store) DeletePlan(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM plans WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) GetPlan(ctx context.Context, id int64) (model.Plan, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+planSelectCols+` FROM plans WHERE id = ?`, id)
	return scanPlan(row)
}

func (s *Store) ListPlans(ctx context.Context) ([]model.Plan, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+planSelectCols+` FROM plans ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []model.Plan
	for rows.Next() {
		p, err := scanPlan(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	if list == nil {
		list = []model.Plan{}
	}
	return list, rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanPlan(r rowScanner) (model.Plan, error) {
	var p model.Plan
	var rateX10 int
	var nodeIDsJSON, bindJSON, createdRaw, updatedRaw string
	err := r.Scan(
		&p.ID, &p.Name, &p.Description, &p.TrafficLimitGB, &rateX10, &p.ValidDays,
		&p.DeviceLimit, &p.ResetCycle, &nodeIDsJSON, &bindJSON, &createdRaw, &updatedRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Plan{}, ErrNotFound
	}
	if err != nil {
		return model.Plan{}, err
	}
	p.TrafficRate = model.TrafficRateFromX10(rateX10)
	_ = json.Unmarshal([]byte(nodeIDsJSON), &p.NodeIDs)
	if p.NodeIDs == nil {
		p.NodeIDs = []int{}
	}
	_ = json.Unmarshal([]byte(bindJSON), &p.InboundBindings)
	if p.InboundBindings == nil {
		p.InboundBindings = []model.PlanInboundBinding{}
	}
	p.CreatedAt = parseTime(createdRaw)
	p.UpdatedAt = parseTime(updatedRaw)
	return p, nil
}

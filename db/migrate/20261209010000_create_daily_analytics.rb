class CreateDailyAnalytics < ActiveRecord::Migration[8.1]
  def change
    create_table :analytics_counters, id: :uuid do |t|
      t.date :day, null: false
      t.string :metric, null: false
      t.string :referrer_category, null: false, default: ""
      t.bigint :total, null: false
      t.boolean :exported, null: false, default: false
      t.index %i[day metric referrer_category], unique: true
    end

    create_table :pending_first_check_counts, id: false do |t|
      t.uuid :library_id, primary_key: true
      t.foreign_key :libraries, on_delete: :cascade
    end
  end
end

class RetireLinkedAnalytics < ActiveRecord::Migration[8.1]
  def up
    drop_table :analytics_events
    drop_table :analytics_registrations
    drop_table :analytics_consents
    safety_assured { remove_column :erasures, :analytics_ids }
  end

  def down
    require_relative "20261209000000_create_product_analytics"
    CreateProductAnalytics.new.migrate(:up)
  end
end
